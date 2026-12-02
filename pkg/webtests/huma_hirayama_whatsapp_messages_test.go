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

package webtests

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/routes"

	"github.com/stretchr/testify/require"
)

func TestHirayamaWhatsAppMessageOutbox(t *testing.T) {
	const (
		workerKey  = "fixture-only-connector-key-1234567890"
		route      = "/api/v2/integrations/whatsapp"
		firstID    = "bb6331c2-e2ca-4d34-8336-6b85176ccc25"
		secondID   = "f9c6707d-0426-44fe-9de0-d681d1f3358e"
		thirdID    = "e2afc49a-befe-4589-a1e9-9b2280e3f573"
		dummyPhone = "12025550101"
		dummyText  = "Conteúdo sintético do teste."
	)
	t.Setenv("HIRAYAMA_WHATSAPP_CONNECTOR_KEY", workerKey)
	t.Setenv("HIRAYAMA_WHATSAPP_OWNER_ID", "1")

	e, err := setupTestEnv()
	require.NoError(t, err)
	t.Cleanup(func() {
		session := db.NewAutocommitSession()
		defer session.Close()
		_, err := session.ID(1).Delete(&models.HirayamaWhatsAppRelay{})
		require.NoError(t, err)
		_, err = session.In("request_id", firstID, secondID, thirdID).Delete(&models.HirayamaWhatsAppMessage{})
		require.NoError(t, err)
	})
	owner := humaTokenFor(t, &testuser1)
	other := humaTokenFor(t, &testuser2)
	receiver := routes.NewEcho()
	routes.RegisterRoutes(receiver)

	worker := func(key, data string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, route+"/connector", strings.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Hirayama-Connector-Key", key)
		rec := httptest.NewRecorder()
		receiver.ServeHTTP(rec, req)
		return rec
	}
	queue := func(id, phone, content, token string) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]string{"request_id": id, "phone": phone, "text": content})
		require.NoError(t, err)
		return humaRequest(t, e, http.MethodPost, route+"/messages", string(body), token, "")
	}
	status := func(id, token string) *httptest.ResponseRecorder {
		return humaRequest(t, e, http.MethodGet, route+"/messages/"+id, "", token, "")
	}
	expire := func(id string) {
		session := db.NewAutocommitSession()
		defer session.Close()
		n, err := session.ID(id).Cols("expires_at").Update(&models.HirayamaWhatsAppMessage{
			ExpiresAt: time.Now().Add(-time.Minute).UTC(),
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
	}
	require.Equal(t, http.StatusUnauthorized, queue(firstID, dummyPhone, dummyText, "").Code)
	require.Equal(t, http.StatusForbidden, queue(firstID, dummyPhone, dummyText, other).Code)
	require.Equal(t, http.StatusNotFound, status(firstID, owner).Code)
	require.Equal(t, http.StatusServiceUnavailable, queue(firstID, dummyPhone, dummyText, owner).Code)

	require.Equal(t, http.StatusOK, worker(workerKey, `{"state":"open"}`).Code)
	require.Equal(t, http.StatusServiceUnavailable, queue(firstID, dummyPhone, dummyText, owner).Code,
		"an older worker cannot consume an outbound message")
	require.Equal(t, http.StatusOK, worker(workerKey, `{"state":"open","can_send":true}`).Code)
	connected := humaRequest(t, e, http.MethodGet, route, "", owner, "")
	require.Contains(t, connected.Body.String(), `"can_send":true`)

	invalid := queue(firstID, "+12025550101", dummyText, owner)
	require.Equal(t, http.StatusUnprocessableEntity, invalid.Code)
	require.NotContains(t, invalid.Body.String(), dummyText)

	q := queue(firstID, dummyPhone, dummyText, owner)
	require.Equal(t, http.StatusAccepted, q.Code, q.Body.String())
	require.Contains(t, q.Header().Get("Cache-Control"), "no-store")
	require.Contains(t, q.Body.String(), `"state":"queued"`)
	require.NotContains(t, q.Body.String(), dummyPhone)
	require.NotContains(t, q.Body.String(), dummyText)
	require.Equal(t, http.StatusAccepted, queue(firstID, dummyPhone, dummyText, owner).Code)
	require.Equal(t, http.StatusConflict, queue(firstID, dummyPhone, "Different text", owner).Code)
	require.Equal(t, http.StatusTooManyRequests, queue(secondID, dummyPhone, dummyText, owner).Code)
	require.Equal(t, http.StatusForbidden, status(firstID, other).Code)

	stored, found, err := models.ReadHirayamaWhatsAppMessage(t.Context(), firstID)
	require.NoError(t, err)
	require.True(t, found)
	require.NotEmpty(t, stored.SealedPayload)
	require.NotContains(t, stored.SealedPayload, dummyText)
	require.NotContains(t, stored.SealedPayload, dummyPhone)

	const poll = `{"state":"open","can_send":true,"accept_messages":true}`
	require.Equal(t, http.StatusForbidden, worker("wrong-key", poll).Code)
	idle := worker(workerKey, `{"state":"open","can_send":true,"accept_messages":false}`)
	require.Equal(t, http.StatusOK, idle.Code, idle.Body.String())
	require.JSONEq(t, "{}", idle.Body.String())

	claim := worker(workerKey, poll)
	require.Equal(t, http.StatusOK, claim.Code, claim.Body.String())
	require.JSONEq(t, `{"message":{"request_id":"`+firstID+`","phone":"`+dummyPhone+`","text":"`+dummyText+`"}}`, claim.Body.String())
	require.JSONEq(t, "{}", worker(workerKey, poll).Body.String(), "an HTTP retry cannot claim the same message")
	require.Contains(t, status(firstID, owner).Body.String(), `"state":"sending"`)
	require.Equal(t, http.StatusTooManyRequests, queue(secondID, dummyPhone, dummyText, owner).Code)
	stored, _, err = models.ReadHirayamaWhatsAppMessage(t.Context(), firstID)
	require.NoError(t, err)
	require.Empty(t, stored.SealedPayload)

	report := `{"state":"open","can_send":true,"message_result":{"request_id":"` + firstID + `","state":"accepted"}}`
	require.Equal(t, http.StatusOK, worker(workerKey, report).Code)
	require.Equal(t, http.StatusOK, worker(workerKey, report).Code, "an HTTP retry can report the same outcome")
	require.Contains(t, status(firstID, owner).Body.String(), `"state":"accepted"`)
	require.Contains(t, queue(firstID, dummyPhone, dummyText, owner).Body.String(), `"state":"accepted"`)
	require.JSONEq(t, "{}", worker(workerKey, poll).Body.String())

	q = queue(secondID, dummyPhone, dummyText, owner)
	require.Equal(t, http.StatusAccepted, q.Code, q.Body.String())
	claim = worker(workerKey, poll)
	require.Contains(t, claim.Body.String(), secondID)
	expire(secondID)
	require.Contains(t, status(secondID, owner).Body.String(), `"state":"uncertain"`)
	require.JSONEq(t, "{}", worker(workerKey, poll).Body.String())
	late := `{"state":"open","can_send":true,"message_result":{"request_id":"` + secondID + `","state":"accepted"}}`
	require.Equal(t, http.StatusOK, worker(workerKey, late).Code)
	require.Contains(t, status(secondID, owner).Body.String(), `"state":"accepted"`)

	q = queue(thirdID, dummyPhone, dummyText, owner)
	require.Equal(t, http.StatusAccepted, q.Code, q.Body.String())
	expire(thirdID)
	require.JSONEq(t, "{}", worker(workerKey, poll).Body.String())
	require.Contains(t, status(thirdID, owner).Body.String(), `"state":"rejected"`)
	stored, _, err = models.ReadHirayamaWhatsAppMessage(t.Context(), thirdID)
	require.NoError(t, err)
	require.Empty(t, stored.SealedPayload)
	require.Nil(t, stored.ActiveSlot)
}
