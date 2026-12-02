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

package apiv2

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"
	"time"

	"code.vikunja.io/api/pkg/models"

	"github.com/danielgtaylor/huma/v2"
)

const (
	hirayamaWhatsAppConnectorRoute = "/integrations/whatsapp/connector"
	whatsAppConnectorHeader        = "X-Hirayama-Connector-Key"
	whatsAppConnectorFreshness     = 40 * time.Second
	whatsAppPairWindow             = 2 * time.Minute
)

// HirayamaWhatsAppConnectorPath is reserved for the outbound device connector.
const HirayamaWhatsAppConnectorPath = GroupPrefix + hirayamaWhatsAppConnectorRoute

type whatsAppConnectorRelay struct {
	keyHash               [sha256.Size]byte
	aead                  cipher.AEAD
	messageCipher         cipher.AEAD
	messageFingerprintKey [sha256.Size]byte
}

type whatsAppConnectorInput struct {
	Body struct {
		CanSend        bool                            `json:"can_send,omitempty" doc:"The connected device supports outbound messaging."`
		AcceptMessages bool                            `json:"accept_messages,omitempty" doc:"Accept one new send only if the device is idle."`
		MessageResult  *whatsAppConnectorMessageResult `json:"message_result,omitempty" doc:"Report the outcome of a previously claimed message."`
		State          string                          `json:"state" enum:"open,connecting,close" doc:"Device connection state."`
		RequestID      string                          `json:"request_id,omitempty" maxLength:"22" doc:"The opaque identifier of the active pairing request."`
		QR             string                          `json:"qr,omitempty" maxLength:"262166" doc:"Temporary pairing image in base64 PNG format."`
		QRExpiresAt    string                          `json:"qr_expires_at,omitempty" format:"date-time" doc:"Absolute expiration time of the image."`
	}
}

type whatsAppConnectorOutput struct {
	Body struct {
		RequestID string                    `json:"request_id,omitempty"`
		PairUntil string                    `json:"pair_until,omitempty"`
		Message   *whatsAppConnectorMessage `json:"message,omitempty"`
	}
}

func newWhatsAppConnectorRelay(key string) *whatsAppConnectorRelay {
	if len(key) < 32 || len(key) > 256 {
		return nil
	}

	// The connector secret is generated randomly. Separate the storage key
	// from the HTTP authentication credentials.
	qrCipher := newWhatsAppRelayCipher(sha256.Sum256([]byte("hirayama-whatsapp-relay-qr-v1\x00" + key)))
	messageCipher := newWhatsAppRelayCipher(sha256.Sum256([]byte("hirayama-whatsapp-message-v1\x00" + key)))
	if qrCipher == nil || messageCipher == nil {
		return nil
	}
	return &whatsAppConnectorRelay{
		keyHash:               sha256.Sum256([]byte(key)),
		aead:                  qrCipher,
		messageCipher:         messageCipher,
		messageFingerprintKey: sha256.Sum256([]byte("hirayama-whatsapp-message-fingerprint-v1\x00" + key)),
	}
}

func newWhatsAppRelayCipher(key [sha256.Size]byte) cipher.AEAD {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil
	}
	result, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil
	}
	return result
}

func (s *hirayamaWhatsApp) registerConnector(api huma.API) {
	Register(api, huma.Operation{
		OperationID:   "hirayama-whatsapp-connector",
		Summary:       "Synchronize the dedicated WhatsApp connector",
		Description:   "Receives the local connector heartbeat and pairing image using its separate service key.",
		Method:        http.MethodPost,
		Path:          hirayamaWhatsAppConnectorRoute,
		Hidden:        true,
		Security:      publicSecurity,
		DefaultStatus: http.StatusOK,
		MaxBodyBytes:  whatsAppQRLimit + 4096,
		Middlewares: huma.Middlewares{func(ctx huma.Context, next func(huma.Context)) {
			ctx.SetHeader("Cache-Control", "private, no-store")
			if s.connector == nil || s.ownerID <= 0 {
				_ = huma.WriteErr(api, ctx, http.StatusNotFound, "Conector não configurado.")
				return
			}
			key := ctx.Header(whatsAppConnectorHeader)
			digest := sha256.Sum256([]byte(key))
			if ctx.Header("Origin") != "" || ctx.Header("Sec-Fetch-Site") != "" ||
				subtle.ConstantTimeCompare(s.connector.keyHash[:], digest[:]) != 1 {
				_ = huma.WriteErr(api, ctx, http.StatusForbidden, "Acesso restrito ao conector.")
				return
			}
			next(ctx)
		}},
	}, s.syncConnector)
}

func (s *hirayamaWhatsApp) syncConnector(ctx context.Context, in *whatsAppConnectorInput) (*whatsAppConnectorOutput, error) {
	if in.Body.State != "open" && in.Body.State != "connecting" && in.Body.State != "close" {
		return nil, huma.Error422UnprocessableEntity("Estado do conector inválido.")
	}
	qr, fromWorkerExpiry := "", time.Time{}
	if in.Body.QR != "" {
		qr = whatsAppQRDataURL(in.Body.QR)
		var err error
		fromWorkerExpiry, err = time.Parse(time.RFC3339Nano, in.Body.QRExpiresAt)
		if in.Body.RequestID == "" || qr == "" || err != nil {
			return nil, huma.Error422UnprocessableEntity("Código de pareamento inválido.")
		}
	}
	if report := in.Body.MessageResult; report != nil {
		err := models.CompleteHirayamaWhatsAppMessage(ctx, report.RequestID, report.State)
		if errors.Is(err, models.ErrHirayamaWhatsAppMessageNotClaimed) {
			return nil, huma.Error409Conflict("Envio não está em andamento.")
		}
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("Não foi possível registrar o resultado do envio.")
		}
	}
	state, err := models.UpdateHirayamaWhatsAppRelay(ctx, func(state *models.HirayamaWhatsAppRelay, now time.Time) bool {
		state.WorkerAt = now
		state.WorkerState = in.Body.State
		if in.Body.State == "open" && in.Body.CanSend {
			state.WorkerState = whatsAppSendWorkerState
		}
		if in.Body.State == "open" || !whatsAppPairActive(*state, now) {
			state.RequestID, state.SealedQR = "", ""
			state.PairUntil, state.QRExpiresAt = time.Time{}, time.Time{}
			return true
		}

		if !state.QRExpiresAt.After(now) {
			state.SealedQR, state.QRExpiresAt = "", time.Time{}
		}
		expiresAt := fromWorkerExpiry.UTC().Truncate(time.Second)
		expiresAt = minWhatsAppTime(expiresAt, minWhatsAppTime(state.PairUntil, now.Add(whatsAppQRDisplayDuration)))
		if qr != "" && state.RequestID == in.Body.RequestID && expiresAt.After(now) && expiresAt.After(state.QRExpiresAt) {
			state.SealedQR = base64.RawStdEncoding.EncodeToString(s.connector.aead.Seal(nil, nil, []byte(qr), whatsAppQRAAD(state.RequestID, expiresAt)))
			state.QRExpiresAt = expiresAt
		}
		return true
	})
	if err != nil {
		return nil, huma.Error503ServiceUnavailable("O conector está temporariamente indisponível.")
	}

	out := &whatsAppConnectorOutput{}
	now := time.Now()
	if whatsAppPairActive(state, now) {
		out.Body.RequestID = state.RequestID
		out.Body.PairUntil = state.PairUntil.UTC().Format(time.RFC3339)
	}
	if in.Body.MessageResult == nil && in.Body.AcceptMessages && whatsAppCanSend(state, now) {
		out.Body.Message, err = s.connector.claimMessage(ctx)
		if err != nil {
			return nil, huma.Error503ServiceUnavailable("Não foi possível preparar o envio em andamento.")
		}
	}
	return out, nil
}

func whatsAppPairActive(state models.HirayamaWhatsAppRelay, now time.Time) bool {
	return state.RequestID != "" && state.PairUntil.After(now)
}

func whatsAppRelayAvailability(state models.HirayamaWhatsAppRelay, now time.Time) string {
	if !state.WorkerAt.After(now.Add(-whatsAppConnectorFreshness)) {
		return "unavailable"
	}
	if state.WorkerState == "open" || state.WorkerState == whatsAppSendWorkerState {
		return "connected"
	}
	if whatsAppPairActive(state, now) {
		return "pairing"
	}
	return "idle"
}

func (s *whatsAppConnectorRelay) ownerResponse(state models.HirayamaWhatsAppRelay) *whatsAppConnectionOutput {
	now := time.Now()
	out := whatsAppResponse(whatsAppRelayAvailability(state, now))
	out.Body.CanSend = whatsAppCanSend(state, now)
	if out.Body.State != "pairing" || !state.QRExpiresAt.After(now) || state.SealedQR == "" {
		return out
	}
	sealed, err := base64.RawStdEncoding.DecodeString(state.SealedQR)
	if err != nil {
		return out
	}
	plain, err := s.aead.Open(nil, nil, sealed, whatsAppQRAAD(state.RequestID, state.QRExpiresAt))
	if err == nil {
		out.Body.QR = string(plain)
		out.Body.QRExpiresAt = state.QRExpiresAt.UTC().Format(time.RFC3339)
	}
	return out
}

func (s *whatsAppConnectorRelay) connection(ctx context.Context) (*whatsAppConnectionOutput, error) {
	state, err := models.ReadHirayamaWhatsAppRelay(ctx)
	if err != nil {
		return nil, huma.Error503ServiceUnavailable("O conector está temporariamente indisponível.")
	}
	return s.ownerResponse(state), nil
}

func (s *whatsAppConnectorRelay) pair(ctx context.Context) (*whatsAppConnectionOutput, error) {
	var randomID [16]byte
	if _, err := rand.Read(randomID[:]); err != nil {
		return nil, huma.Error500InternalServerError("Não foi possível iniciar o pareamento.")
	}
	requestID := base64.RawURLEncoding.EncodeToString(randomID[:])
	state, err := models.UpdateHirayamaWhatsAppRelay(ctx, func(state *models.HirayamaWhatsAppRelay, now time.Time) bool {
		if whatsAppRelayAvailability(*state, now) != "idle" {
			return false
		}
		state.RequestID, state.SealedQR = requestID, ""
		state.PairUntil, state.QRExpiresAt = now.Add(whatsAppPairWindow), time.Time{}
		return true
	})
	if err != nil {
		return nil, huma.Error503ServiceUnavailable("O conector está temporariamente indisponível.")
	}
	return s.ownerResponse(state), nil
}

func whatsAppQRAAD(requestID string, expiresAt time.Time) []byte {
	return []byte(requestID + "\x00" + strconv.FormatInt(expiresAt.Unix(), 10))
}

func minWhatsAppTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
