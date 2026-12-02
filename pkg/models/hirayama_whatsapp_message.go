// Vikunja is a to-do list application to facilitate your life.
// Copyright 2018-present Vikunja and contributors. All rights reserved.
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package models

import (
	"context"
	"errors"
	"time"

	"code.vikunja.io/api/pkg/db"

	"xorm.io/xorm"
)

const (
	HirayamaWhatsAppQueued        = "queued"
	HirayamaWhatsAppSending       = "sending"
	HirayamaWhatsAppAccepted      = "accepted"
	HirayamaWhatsAppRejected      = "rejected"
	HirayamaWhatsAppUncertain     = "uncertain"
	hirayamaWhatsAppQueueLifetime = 2 * time.Minute
	hirayamaWhatsAppSendLifetime  = 90 * time.Second
)

var (
	ErrHirayamaWhatsAppMessageBusy       = errors.New("a WhatsApp message is already active")
	ErrHirayamaWhatsAppMessageNotClaimed = errors.New("WhatsApp message was not claimed")
)

// HirayamaWhatsAppMessage stores one owner-approved send. A nullable unique
// active slot allows a single queued or sending message. The idempotency
// fingerprint and outcome remain after the encrypted payload is erased.
type HirayamaWhatsAppMessage struct {
	RequestID     string    `xorm:"pk varchar(36) not null"`
	State         string    `xorm:"varchar(12) not null"`
	Fingerprint   string    `xorm:"varchar(64) not null"`
	SealedPayload string    `xorm:"longtext not null"`
	ActiveSlot    *int64    `xorm:"unique null"`
	ExpiresAt     time.Time `xorm:"not null"`
}

func (HirayamaWhatsAppMessage) TableName() string { return "hirayama_whatsapp_message" }

func newHirayamaWhatsAppMessageSession(ctx context.Context) *xorm.Session {
	s := db.NewAutocommitSession()
	db.SetSessionContext(ctx, s)
	return s
}

// readCurrentHirayamaWhatsAppMessage materializes timeouts with a state-checked
// update so a late result and expiration cannot overwrite each other.
func readCurrentHirayamaWhatsAppMessage(s *xorm.Session, requestID string) (HirayamaWhatsAppMessage, bool, error) {
	for range 3 {
		row := HirayamaWhatsAppMessage{RequestID: requestID}
		found, err := s.NoCache().ID(requestID).Get(&row)
		if err != nil || !found || row.ActiveSlot == nil || row.ExpiresAt.After(time.Now()) {
			return row, found, err
		}
		unclaimed := row.State == HirayamaWhatsAppQueued
		if unclaimed {
			row.State = HirayamaWhatsAppRejected
		} else {
			row.State = HirayamaWhatsAppUncertain
		}
		expected := HirayamaWhatsAppSending
		if unclaimed {
			expected = HirayamaWhatsAppQueued
		}
		row.SealedPayload, row.ActiveSlot = "", nil
		n, err := s.ID(requestID).Where("state = ?", expected).
			Cols("state", "sealed_payload", "active_slot").Update(&row)
		if err != nil || n == 1 {
			return row, true, err
		}
	}
	return HirayamaWhatsAppMessage{}, false, errHirayamaWhatsAppRelayConflict
}

func ReadHirayamaWhatsAppMessage(ctx context.Context, requestID string) (HirayamaWhatsAppMessage, bool, error) {
	s := newHirayamaWhatsAppMessageSession(ctx)
	defer s.Close()
	return readCurrentHirayamaWhatsAppMessage(s, requestID)
}

func activeHirayamaWhatsAppMessage(s *xorm.Session) (HirayamaWhatsAppMessage, error) {
	row := HirayamaWhatsAppMessage{}
	found, err := s.NoCache().Where("active_slot = ?", 1).Get(&row)
	if err != nil || !found || row.ExpiresAt.After(time.Now()) {
		return row, err
	}
	row, _, err = readCurrentHirayamaWhatsAppMessage(s, row.RequestID)
	return row, err
}

func EnqueueHirayamaWhatsAppMessage(ctx context.Context, row HirayamaWhatsAppMessage) (HirayamaWhatsAppMessage, error) {
	s := newHirayamaWhatsAppMessageSession(ctx)
	defer s.Close()

	if previous, found, err := readCurrentHirayamaWhatsAppMessage(s, row.RequestID); err != nil || found {
		return previous, err
	}
	active, err := activeHirayamaWhatsAppMessage(s)
	if err != nil {
		return row, err
	}
	if active.ActiveSlot != nil {
		// An identical request racing the initial read is an idempotent replay.
		if active.RequestID == row.RequestID {
			return active, nil
		}
		return row, ErrHirayamaWhatsAppMessageBusy
	}

	slot := int64(1)
	row.ActiveSlot = &slot
	row.State = HirayamaWhatsAppQueued
	row.ExpiresAt = time.Now().UTC().Add(hirayamaWhatsAppQueueLifetime).Truncate(time.Second)
	if _, err = s.Insert(&row); err == nil {
		return row, nil
	}
	// A concurrent insert may have taken either the request ID or active slot.
	if previous, found, readErr := readCurrentHirayamaWhatsAppMessage(s, row.RequestID); readErr == nil && found {
		return previous, nil
	}
	if active, readErr := activeHirayamaWhatsAppMessage(s); readErr == nil && active.ActiveSlot != nil {
		return row, ErrHirayamaWhatsAppMessageBusy
	}
	return row, err
}

func ClaimHirayamaWhatsAppMessage(ctx context.Context) (HirayamaWhatsAppMessage, error) {
	s := newHirayamaWhatsAppMessageSession(ctx)
	defer s.Close()

	row, err := activeHirayamaWhatsAppMessage(s)
	if err != nil || row.State != HirayamaWhatsAppQueued {
		return HirayamaWhatsAppMessage{}, err
	}
	payload := row.SealedPayload
	row.SealedPayload = ""
	row.State = HirayamaWhatsAppSending
	now := time.Now().UTC()
	row.ExpiresAt = now.Add(hirayamaWhatsAppSendLifetime).Truncate(time.Second)
	// Whoever commits this transition first gets the only copy handed to the
	// relay. A lost response must never put this payload back into the queue.
	n, err := s.ID(row.RequestID).Where("state = ? AND expires_at > ?",
		HirayamaWhatsAppQueued, now).
		Cols("state", "sealed_payload", "expires_at").Update(&row)
	if err != nil || n == 0 {
		return HirayamaWhatsAppMessage{}, err
	}
	row.SealedPayload = payload
	return row, nil
}

func CompleteHirayamaWhatsAppMessage(ctx context.Context, requestID, outcome string) error {
	s := newHirayamaWhatsAppMessageSession(ctx)
	defer s.Close()

	where := s.ID(requestID)
	if outcome == HirayamaWhatsAppUncertain {
		where = where.Where("state = ?", HirayamaWhatsAppSending)
	} else {
		where = where.In("state", HirayamaWhatsAppSending, HirayamaWhatsAppUncertain)
	}
	row := HirayamaWhatsAppMessage{State: outcome}
	n, err := where.Cols("state", "sealed_payload", "active_slot").Update(&row)
	if err != nil || n > 0 {
		return err
	}
	current, found, err := readCurrentHirayamaWhatsAppMessage(s, requestID)
	if err != nil {
		return err
	}
	// Reporting a result can be retried after a lost connector response.
	if found && (current.State == outcome ||
		(outcome == HirayamaWhatsAppUncertain &&
			(current.State == HirayamaWhatsAppAccepted || current.State == HirayamaWhatsAppRejected))) {
		return nil
	}
	return ErrHirayamaWhatsAppMessageNotClaimed
}
