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
)

// HirayamaWhatsAppRelay is the singleton rendezvous for the outbound connector.
// The pairing image is stored exclusively as authenticated ciphertext.
type HirayamaWhatsAppRelay struct {
	ID          int64     `xorm:"pk not null"`
	Revision    int64     `xorm:"bigint not null"`
	WorkerState string    `xorm:"varchar(12) not null"`
	WorkerAt    time.Time `xorm:"null"`
	RequestID   string    `xorm:"varchar(32) not null"`
	PairUntil   time.Time `xorm:"null"`
	SealedQR    string    `xorm:"longtext not null"`
	QRExpiresAt time.Time `xorm:"null"`
}

func (HirayamaWhatsAppRelay) TableName() string {
	return "hirayama_whatsapp_relay"
}

const hirayamaWhatsAppRelayID = 1

var errHirayamaWhatsAppRelayConflict = errors.New("WhatsApp relay updated concurrently")

func ReadHirayamaWhatsAppRelay(ctx context.Context) (HirayamaWhatsAppRelay, error) {
	s := db.NewReadSession()
	defer s.Close()
	db.SetSessionContext(ctx, s)

	state := HirayamaWhatsAppRelay{ID: hirayamaWhatsAppRelayID}
	_, err := s.NoCache().Get(&state)
	return state, err
}

// UpdateHirayamaWhatsAppRelay commits a revision-checked change, independent
// of the current API process. A false return from change leaves the row alone.
func UpdateHirayamaWhatsAppRelay(ctx context.Context, change func(*HirayamaWhatsAppRelay, time.Time) bool) (HirayamaWhatsAppRelay, error) {
	s := db.NewAutocommitSession()
	defer s.Close()
	db.SetSessionContext(ctx, s)

	for range 5 {
		state := HirayamaWhatsAppRelay{ID: hirayamaWhatsAppRelayID}
		found, err := s.NoCache().Get(&state)
		if err != nil {
			return state, err
		}
		revision := state.Revision
		if !change(&state, time.Now().UTC().Truncate(time.Second)) {
			return state, nil
		}
		state.Revision++
		if !found {
			if _, err = s.Insert(&state); err == nil {
				return state, nil
			}
			// Another API process may have initialized the singleton.
			exists, readErr := s.NoCache().ID(hirayamaWhatsAppRelayID).Exist(&HirayamaWhatsAppRelay{})
			if readErr != nil || !exists {
				return state, err
			}
			continue
		}
		changed, err := s.ID(hirayamaWhatsAppRelayID).Where("revision = ?", revision).
			Cols("revision", "worker_state", "worker_at", "request_id", "pair_until", "sealed_qr", "qr_expires_at").
			Update(&state)
		if err != nil || changed == 1 {
			return state, err
		}
	}
	return HirayamaWhatsAppRelay{}, errHirayamaWhatsAppRelayConflict
}
