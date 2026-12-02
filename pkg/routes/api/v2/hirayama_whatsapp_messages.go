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
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"code.vikunja.io/api/pkg/models"

	"github.com/danielgtaylor/huma/v2"
)

const (
	whatsAppMessageRoute     = "/integrations/whatsapp/messages"
	whatsAppSendWorkerState  = "open-send"
	whatsAppMessageIDPattern = "^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$"
)

var (
	whatsAppMessageID    = regexp.MustCompile(whatsAppMessageIDPattern)
	whatsAppMessagePhone = regexp.MustCompile("^[1-9][0-9]{7,14}$")
)

// WhatsAppMessagePayload defines the message text and verified recipient number.
type WhatsAppMessagePayload struct {
	Phone string `json:"phone" pattern:"^[1-9][0-9]{7,14}$" doc:"International number including the country code, digits only."`
	Text  string `json:"text" minLength:"1" maxLength:"2000" doc:"The exact text to send to this WhatsApp number."`
}

type whatsAppMessageCreateInput struct {
	Body struct {
		RequestID string `json:"request_id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$" doc:"Client-generated UUID v4. Retry only with the same recipient and content."`
		WhatsAppMessagePayload
	}
}

type whatsAppMessageStatusInput struct {
	RequestID string `path:"request_id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$" doc:"The same UUID v4 used to enqueue the send."`
}

type whatsAppMessageStatusOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         struct {
		RequestID string `json:"request_id" doc:"The idempotency key of the original request."`
		State     string `json:"state" enum:"queued,sending,accepted,rejected,uncertain" doc:"Accepted means acknowledged by the WhatsApp server. Uncertain must never be resent automatically."`
	}
}

type whatsAppConnectorMessage struct {
	RequestID string `json:"request_id" doc:"The idempotency key of the claimed send."`
	WhatsAppMessagePayload
}

type whatsAppConnectorMessageResult struct {
	RequestID string `json:"request_id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$" doc:"The claimed send to update."`
	State     string `json:"state" enum:"accepted,rejected,uncertain" doc:"The actual transport outcome, without recipient or content."`
}

func (s *hirayamaWhatsApp) registerMessages(api huma.API, sessionOnly []map[string][]string) {
	Register(api, huma.Operation{
		OperationID:      "whatsapp-message-create",
		Summary:          "Queue one WhatsApp message",
		Description:      "Queues a single message for the dedicated linked device. Repeating the same request ID with the same content never sends a second message.",
		Method:           http.MethodPost,
		Path:             whatsAppMessageRoute,
		DefaultStatus:    http.StatusAccepted,
		MaxBodyBytes:     16384,
		SkipValidateBody: true, // Huma validation errors can otherwise echo private message text.
		Tags:             []string{"integrations"},
		Security:         sessionOnly,
	}, s.queueMessage)
	Register(api, huma.Operation{
		OperationID: "whatsapp-message-status",
		Summary:     "Get the outcome of one WhatsApp message",
		Description: "Reads the masked state of a message requested by the configured owner. Neither the recipient nor the text is returned.",
		Method:      http.MethodGet,
		Path:        whatsAppMessageRoute + "/{request_id}",
		Tags:        []string{"integrations"},
		Security:    sessionOnly,
	}, s.messageStatus)
}

func whatsAppMessageResponse(row models.HirayamaWhatsAppMessage) *whatsAppMessageStatusOutput {
	out := &whatsAppMessageStatusOutput{CacheControl: "private, no-store"}
	out.Body.RequestID = row.RequestID
	out.Body.State = row.State
	return out
}

func (s *hirayamaWhatsApp) queueMessage(ctx context.Context, in *whatsAppMessageCreateInput) (*whatsAppMessageStatusOutput, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	if s.connector == nil {
		return nil, huma.Error503ServiceUnavailable("O conector local do WhatsApp não está disponível.")
	}
	if !whatsAppMessageID.MatchString(in.Body.RequestID) || !whatsAppMessagePhone.MatchString(in.Body.Phone) {
		return nil, huma.Error422UnprocessableEntity("Use um número internacional com código de país e um identificador válido.")
	}
	if strings.TrimSpace(in.Body.Text) == "" || utf8.RuneCountInString(in.Body.Text) > 2000 || strings.ContainsFunc(in.Body.Text, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) {
		return nil, huma.Error422UnprocessableEntity("Escreva uma mensagem de texto válida.")
	}

	payload, err := json.Marshal(in.Body.WhatsAppMessagePayload)
	if err != nil {
		return nil, huma.Error500InternalServerError("Não foi possível preparar a mensagem.")
	}
	mac := hmac.New(sha256.New, s.connector.messageFingerprintKey[:])
	_, _ = mac.Write(payload)
	fingerprint := hex.EncodeToString(mac.Sum(nil))
	previous, found, err := models.ReadHirayamaWhatsAppMessage(ctx, in.Body.RequestID)
	if err != nil {
		return nil, huma.Error503ServiceUnavailable("Não foi possível consultar o envio.")
	}
	if found {
		return existingWhatsAppMessage(previous, fingerprint)
	}

	relay, err := models.ReadHirayamaWhatsAppRelay(ctx)
	if err != nil || !whatsAppCanSend(relay, time.Now()) {
		return nil, huma.Error503ServiceUnavailable("O conector local precisa estar atualizado e conectado para enviar mensagens.")
	}

	sealed := s.connector.messageCipher.Seal(nil, nil, payload, []byte(in.Body.RequestID))
	row, err := models.EnqueueHirayamaWhatsAppMessage(ctx, models.HirayamaWhatsAppMessage{
		RequestID:     in.Body.RequestID,
		Fingerprint:   fingerprint,
		SealedPayload: base64.RawStdEncoding.EncodeToString(sealed),
	})
	if errors.Is(err, models.ErrHirayamaWhatsAppMessageBusy) {
		return nil, huma.Error429TooManyRequests("Aguarde o envio que já está em andamento.")
	}
	if err != nil {
		return nil, huma.Error503ServiceUnavailable("Não foi possível confirmar a entrada da mensagem na fila.")
	}
	return existingWhatsAppMessage(row, fingerprint)
}

func existingWhatsAppMessage(row models.HirayamaWhatsAppMessage, fingerprint string) (*whatsAppMessageStatusOutput, error) {
	if !hmac.Equal([]byte(row.Fingerprint), []byte(fingerprint)) {
		return nil, huma.Error409Conflict("Este código de envio já está associado a outra mensagem.")
	}
	return whatsAppMessageResponse(row), nil
}

func (s *hirayamaWhatsApp) messageStatus(ctx context.Context, in *whatsAppMessageStatusInput) (*whatsAppMessageStatusOutput, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	row, found, err := models.ReadHirayamaWhatsAppMessage(ctx, in.RequestID)
	if err != nil {
		return nil, huma.Error503ServiceUnavailable("Não foi possível consultar o envio.")
	}
	if !found {
		return nil, huma.Error404NotFound("Envio não localizado.")
	}
	return whatsAppMessageResponse(row), nil
}

func (s *whatsAppConnectorRelay) claimMessage(ctx context.Context) (*whatsAppConnectorMessage, error) {
	row, err := models.ClaimHirayamaWhatsAppMessage(ctx)
	if err != nil || row.RequestID == "" {
		return nil, err
	}
	sealed, decodeErr := base64.RawStdEncoding.DecodeString(row.SealedPayload)
	var payload WhatsAppMessagePayload
	if decodeErr == nil {
		plain, decryptErr := s.messageCipher.Open(nil, nil, sealed, []byte(row.RequestID))
		if decryptErr == nil && json.Unmarshal(plain, &payload) == nil && payload.Phone != "" && payload.Text != "" {
			return &whatsAppConnectorMessage{RequestID: row.RequestID, WhatsAppMessagePayload: payload}, nil
		}
	}
	return nil, models.CompleteHirayamaWhatsAppMessage(ctx, row.RequestID, models.HirayamaWhatsAppRejected)
}

func whatsAppCanSend(state models.HirayamaWhatsAppRelay, now time.Time) bool {
	return state.WorkerState == whatsAppSendWorkerState && whatsAppRelayAvailability(state, now) == "connected"
}
