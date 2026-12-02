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
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/routes"

	"github.com/stretchr/testify/require"
)

func TestHirayamaWhatsAppOwnerIsolation(t *testing.T) {
	t.Setenv("HIRAYAMA_WHATSAPP_OWNER_ID", "1")
	t.Setenv("HIRAYAMA_WHATSAPP_PROVIDER_URL", "https://example.invalid")
	t.Setenv("HIRAYAMA_WHATSAPP_INSTANCE_TOKEN", "")

	e, err := setupTestEnv()
	require.NoError(t, err)
	owner := humaTokenFor(t, &testuser1)
	other := humaTokenFor(t, &testuser2)

	created := humaRequest(t, e, http.MethodPost, "/api/v2/tokens",
		`{"title":"pairing isolation fixture","permissions":{"tasks":["read_all"]},"expires_at":"2099-01-01T00:00:00Z"}`,
		owner, "")
	require.Equal(t, http.StatusCreated, created.Code)
	var apiToken struct {
		Token string `json:"token"`
	}
	require.NoError(t, json.Unmarshal(created.Body.Bytes(), &apiToken))
	require.NotEmpty(t, apiToken.Token)

	for _, route := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v2/integrations/whatsapp"},
		{http.MethodPost, "/api/v2/integrations/whatsapp/pair"},
	} {
		anonymous := humaRequest(t, e, route.method, route.path, "", "", "")
		require.Equal(t, http.StatusUnauthorized, anonymous.Code)
		token := humaRequest(t, e, route.method, route.path, "", apiToken.Token, "")
		require.Equal(t, http.StatusUnauthorized, token.Code)
		denied := humaRequest(t, e, route.method, route.path, "", other, "")
		require.Equal(t, http.StatusForbidden, denied.Code)
		require.Contains(t, denied.Header().Get("Cache-Control"), "no-store")

		allowed := humaRequest(t, e, route.method, route.path, "", owner, "")
		require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
		require.Contains(t, allowed.Header().Get("Cache-Control"), "no-store")
		var body map[string]any
		require.NoError(t, json.Unmarshal(allowed.Body.Bytes(), &body))
		require.Equal(t, false, body["available"])
		require.Equal(t, "unavailable", body["state"])
		require.NotContains(t, body, "qr")
		require.NotContains(t, body, "qr_expires_at")
	}
}

func TestHirayamaWhatsAppLocalConnector(t *testing.T) {
	var pngBytes bytes.Buffer
	require.NoError(t, png.Encode(&pngBytes, image.NewGray(image.Rect(0, 0, 64, 64))))
	const prefix = "data:image/png;base64,"
	expectedQR := prefix + base64.StdEncoding.EncodeToString(pngBytes.Bytes())

	const key = "fixture-instance-token"
	var connects atomic.Int32
	var linked atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("apikey") != key || r.URL.RawQuery != "" {
			http.Error(w, "unexpected connector request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/instance/connectionState/central-suporte-hirayama":
			state := "close"
			if linked.Load() {
				state = "open"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"instance": map[string]string{"state": state},
			})
		case "/instance/connect/central-suporte-hirayama":
			connects.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"base64": expectedQR, "qrExpiresAt": time.Now().Add(20 * time.Second).UTC().Format(time.RFC3339Nano)})
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()

	t.Setenv("HIRAYAMA_WHATSAPP_OWNER_ID", "1")
	t.Setenv("HIRAYAMA_WHATSAPP_LOCAL", "true")
	t.Setenv("HIRAYAMA_WHATSAPP_PROVIDER_URL", provider.URL)
	t.Setenv("HIRAYAMA_WHATSAPP_INSTANCE_TOKEN", key)
	e, err := setupTestEnv()
	require.NoError(t, err)
	owner := humaTokenFor(t, &testuser1)

	const route = "/api/v2/integrations/whatsapp"
	status := humaRequest(t, e, http.MethodGet, route, "", owner, "")
	require.Equal(t, http.StatusOK, status.Code, status.Body.String())
	require.Contains(t, status.Body.String(), `"state":"idle"`)
	require.NotContains(t, status.Body.String(), prefix)
	require.Zero(t, connects.Load())

	requested := humaRequest(t, e, http.MethodPost, route+"/pair", "", owner, "")
	require.Equal(t, http.StatusOK, requested.Code, requested.Body.String())
	require.Contains(t, requested.Header().Get("Cache-Control"), "no-store")
	var body struct {
		Available bool      `json:"available"`
		State     string    `json:"state"`
		QR        string    `json:"qr"`
		ExpiresAt time.Time `json:"qr_expires_at"`
	}
	require.NoError(t, json.Unmarshal(requested.Body.Bytes(), &body))
	require.True(t, body.Available)
	require.Equal(t, "pairing", body.State)
	require.Equal(t, expectedQR, body.QR)
	require.WithinDuration(t, time.Now().Add(20*time.Second), body.ExpiresAt, 3*time.Second)
	require.EqualValues(t, 1, connects.Load())

	again := humaRequest(t, e, http.MethodPost, route+"/pair", "", owner, "")
	require.Equal(t, http.StatusTooManyRequests, again.Code)
	require.EqualValues(t, 1, connects.Load())

	linked.Store(true)
	connected := humaRequest(t, e, http.MethodPost, route+"/pair", "", owner, "")
	require.Equal(t, http.StatusOK, connected.Code)
	require.Contains(t, connected.Body.String(), `"state":"connected"`)
	require.NotContains(t, connected.Body.String(), prefix)
	require.EqualValues(t, 1, connects.Load())
}

func TestHirayamaWhatsAppHostedRelay(t *testing.T) {
	const workerKey = "fixture-only-connector-key-1234567890"
	const route = "/api/v2/integrations/whatsapp"
	const relayRoute = route + "/connector"

	t.Setenv("HIRAYAMA_WHATSAPP_CONNECTOR_KEY", workerKey)
	t.Setenv("HIRAYAMA_WHATSAPP_OWNER_ID", "1")

	var pngBytes bytes.Buffer
	require.NoError(t, png.Encode(&pngBytes, image.NewGray(image.Rect(0, 0, 64, 64))))
	expectedQR := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes.Bytes())

	e, err := setupTestEnv()
	require.NoError(t, err)
	owner := humaTokenFor(t, &testuser1)
	other := humaTokenFor(t, &testuser2)

	// Use a distinct API router to exercise state persistence across requests
	// handled by different serverless instances.
	otherInstance := routes.NewEcho()
	routes.RegisterRoutes(otherInstance)

	worker := func(key, origin string, data map[string]string) *httptest.ResponseRecorder {
		body, err := json.Marshal(data)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, relayRoute, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Hirayama-Connector-Key", key)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		otherInstance.ServeHTTP(rec, req)
		return rec
	}

	status := humaRequest(t, e, http.MethodGet, route, "", owner, "")
	require.Equal(t, http.StatusOK, status.Code)
	require.Contains(t, status.Body.String(), `"state":"unavailable"`)

	before := map[string]string{"state": "close"}
	require.Equal(t, http.StatusForbidden, worker("invalid", "", before).Code)
	require.Equal(t, http.StatusForbidden, humaRequest(t, e, http.MethodPost, relayRoute, `{"state":"close"}`, owner, "").Code)
	browser := worker(workerKey, "https://hirayama-suporte.vercel.app", before)
	require.Equal(t, http.StatusForbidden, browser.Code)
	require.Empty(t, browser.Header().Get("Access-Control-Allow-Origin"))

	idle := worker(workerKey, "", before)
	require.Equal(t, http.StatusOK, idle.Code, idle.Body.String())
	require.JSONEq(t, "{}", idle.Body.String())
	require.Contains(t, idle.Header().Get("Cache-Control"), "no-store")

	requested := humaRequest(t, e, http.MethodPost, route+"/pair", "", owner, "")
	require.Equal(t, http.StatusOK, requested.Code, requested.Body.String())
	require.Contains(t, requested.Body.String(), `"state":"pairing"`)
	require.NotContains(t, requested.Body.String(), "data:image/png")

	poll := worker(workerKey, "", before)
	require.Equal(t, http.StatusOK, poll.Code, poll.Body.String())
	var command map[string]string
	require.NoError(t, json.Unmarshal(poll.Body.Bytes(), &command))
	requestID := command["request_id"]
	require.Len(t, requestID, 22)
	pairUntil, err := time.Parse(time.RFC3339, command["pair_until"])
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(2*time.Minute), pairUntil, 5*time.Second)

	posted := map[string]string{
		"state": "connecting", "request_id": "invalid", "qr": expectedQR,
		"qr_expires_at": time.Now().Add(20 * time.Second).UTC().Format(time.RFC3339Nano),
	}
	stale := worker(workerKey, "", posted)
	require.Equal(t, http.StatusOK, stale.Code, stale.Body.String())
	require.Contains(t, stale.Body.String(), requestID)
	require.NotContains(t, humaRequest(t, e, http.MethodGet, route, "", owner, "").Body.String(), "data:image/png")

	posted["request_id"] = requestID
	reported := worker(workerKey, "", posted)
	require.Equal(t, http.StatusOK, reported.Code, reported.Body.String())
	require.NotContains(t, reported.Body.String(), expectedQR)
	stored, err := models.ReadHirayamaWhatsAppRelay(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, stored.SealedQR)
	require.NotContains(t, stored.SealedQR, expectedQR)
	require.Equal(t, requestID, stored.RequestID)

	denied := humaRequest(t, otherInstance, http.MethodGet, route, "", other, "")
	require.Equal(t, http.StatusForbidden, denied.Code)
	require.NotContains(t, denied.Body.String(), expectedQR)

	displayed := humaRequest(t, otherInstance, http.MethodGet, route, "", owner, "")
	require.Equal(t, http.StatusOK, displayed.Code, displayed.Body.String())
	require.Contains(t, displayed.Header().Get("Cache-Control"), "no-store")
	require.Contains(t, displayed.Body.String(), expectedQR)

	_, err = models.UpdateHirayamaWhatsAppRelay(t.Context(), func(row *models.HirayamaWhatsAppRelay, now time.Time) bool {
		row.QRExpiresAt = now.Add(-time.Second)
		return true
	})
	require.NoError(t, err)
	require.NotContains(t, humaRequest(t, e, http.MethodGet, route, "", owner, "").Body.String(), expectedQR)

	opened := worker(workerKey, "", map[string]string{"state": "open"})
	require.Equal(t, http.StatusOK, opened.Code, opened.Body.String())
	require.JSONEq(t, "{}", opened.Body.String())
	require.Contains(t, humaRequest(t, e, http.MethodPost, route+"/pair", "", owner, "").Body.String(), `"state":"connected"`)
	stored, err = models.ReadHirayamaWhatsAppRelay(t.Context())
	require.NoError(t, err)
	require.Empty(t, stored.SealedQR)
	require.Empty(t, stored.RequestID)
}
