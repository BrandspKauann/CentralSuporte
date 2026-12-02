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
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"code.vikunja.io/api/pkg/modules/auth"
	"code.vikunja.io/api/pkg/modules/humabridge"

	"github.com/danielgtaylor/huma/v2"
)

const (
	hirayamaWhatsAppInstance  = "central-suporte-hirayama"
	whatsAppQRPrefix          = "data:image/png;base64,"
	whatsAppQRLimit           = 262144
	whatsAppQRMaxSide         = 1024
	whatsAppUpstreamLimit     = 1 << 20
	whatsAppPairMinInterval   = 5 * time.Second
	whatsAppQRDisplayDuration = 45 * time.Second
)

type whatsAppConnectionBody struct {
	CanSend     bool   `json:"can_send,omitempty" doc:"True when the connected local device supports outbound messages."`
	Available   bool   `json:"available" doc:"True when the dedicated WhatsApp connector is available."`
	State       string `json:"state" enum:"unavailable,idle,pairing,connected" doc:"Current connection state."`
	QR          string `json:"qr,omitempty" doc:"Temporary pairing PNG data URL. Visible only to the owner during an active pairing request."`
	QRExpiresAt string `json:"qr_expires_at,omitempty" format:"date-time" doc:"UTC deadline after which the Central stops displaying the QR; the provider may expire it sooner."`
}

type whatsAppConnectionOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         whatsAppConnectionBody
}

type whatsAppEvolutionResponse struct {
	Instance struct {
		State string `json:"state"`
	} `json:"instance"`
	Base64 string `json:"base64"`
	QRCode struct {
		Base64 string `json:"base64"`
	} `json:"qrcode"`
	Error       bool   `json:"error"`
	QRExpiresAt string `json:"qrExpiresAt"`
}

type hirayamaWhatsApp struct {
	ownerID   int64
	provider  string
	key       string
	client    *http.Client
	connector *whatsAppConnectorRelay

	mu       sync.Mutex
	lastPair time.Time
}

func init() { AddRouteRegistrar(RegisterHirayamaWhatsAppRoutes) }

func whatsAppProviderOrigin(raw string, local bool) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return ""
	}
	if u.Scheme == "https" {
		return "https://" + u.Host
	}
	if u.Scheme != "http" || !local {
		return ""
	}

	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return ""
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost":
		return "http://" + u.Host
	default:
		return ""
	}
}

func RegisterHirayamaWhatsAppRoutes(api huma.API) {
	id, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("HIRAYAMA_WHATSAPP_OWNER_ID")), 10, 64)
	if err != nil {
		id = 0
	}
	s := &hirayamaWhatsApp{
		ownerID:   id,
		provider:  whatsAppProviderOrigin(os.Getenv("HIRAYAMA_WHATSAPP_PROVIDER_URL"), os.Getenv("HIRAYAMA_WHATSAPP_LOCAL") == "true"),
		key:       strings.TrimSpace(os.Getenv("HIRAYAMA_WHATSAPP_INSTANCE_TOKEN")),
		connector: newWhatsAppConnectorRelay(strings.TrimSpace(os.Getenv("HIRAYAMA_WHATSAPP_CONNECTOR_KEY"))),
		client: &http.Client{
			Timeout:       12 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}

	sessionOnly := []map[string][]string{{"JWTKeyAuth": {}}}
	Register(api, huma.Operation{
		OperationID: "whatsapp-connection",
		Summary:     "Get the Hirayama WhatsApp connection",
		Description: "Reads the dedicated connector status and any code from an active owner-initiated pairing request. Requires the configured owner's user session.",
		Method:      http.MethodGet,
		Path:        "/integrations/whatsapp",
		Tags:        []string{"integrations"},
		Security:    sessionOnly,
	}, s.connection)
	Register(api, huma.Operation{
		OperationID:   "whatsapp-pair",
		Summary:       "Request a WhatsApp pairing QR",
		Description:   "Requests a temporary QR only for the configured owner. An already connected account remains connected.",
		Method:        http.MethodPost,
		Path:          "/integrations/whatsapp/pair",
		DefaultStatus: http.StatusOK,
		Tags:          []string{"integrations"},
		Security:      sessionOnly,
	}, s.pair)
	s.registerConnector(api)
	s.registerMessages(api, sessionOnly)
}

func (s *hirayamaWhatsApp) authorize(ctx context.Context) error {
	ec := humabridge.EchoContextFrom(ctx)
	if ec == nil {
		return huma.Error401Unauthorized("Entre na Central de Suporte para continuar.")
	}
	ec.Response().Header().Set("Cache-Control", "private, no-store")
	if s.ownerID <= 0 || ec.Get("api_token") != nil || auth.SessionUserIDFromContext(ec) != s.ownerID {
		return huma.Error403Forbidden("Esta integração está disponível para o responsável pelo WhatsApp.")
	}
	return nil
}

func (s *hirayamaWhatsApp) call(ctx context.Context, action string) (whatsAppEvolutionResponse, bool) {
	var result whatsAppEvolutionResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.provider+"/instance/"+action+"/"+hirayamaWhatsAppInstance, nil)
	if err != nil {
		return result, false
	}
	req.Header.Set("apikey", s.key)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cache-Control", "no-cache, no-store")
	res, err := s.client.Do(req)
	if err != nil {
		return result, false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return result, false
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, whatsAppUpstreamLimit+1))
	if err != nil || len(body) > whatsAppUpstreamLimit || json.Unmarshal(body, &result) != nil || result.Error {
		return result, false
	}
	return result, true
}

func (s *hirayamaWhatsApp) state(ctx context.Context) string {
	if s.provider == "" || s.key == "" {
		return "unavailable"
	}
	res, ok := s.call(ctx, "connectionState")
	if !ok {
		return "unavailable"
	}
	switch res.Instance.State {
	case "open":
		return "connected"
	case "connecting":
		return "pairing"
	case "close", "closed":
		return "idle"
	default:
		return "unavailable"
	}
}

func whatsAppResponse(state string) *whatsAppConnectionOutput {
	return &whatsAppConnectionOutput{
		CacheControl: "private, no-store",
		Body:         whatsAppConnectionBody{Available: state != "unavailable", State: state},
	}
}

func (s *hirayamaWhatsApp) connection(ctx context.Context, _ *struct{}) (*whatsAppConnectionOutput, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	if s.connector != nil {
		return s.connector.connection(ctx)
	}
	return whatsAppResponse(s.state(ctx)), nil
}

func (s *hirayamaWhatsApp) pair(ctx context.Context, _ *struct{}) (*whatsAppConnectionOutput, error) {
	if err := s.authorize(ctx); err != nil {
		return nil, err
	}
	if s.connector != nil {
		return s.connector.pair(ctx)
	}
	state := s.state(ctx)
	if state == "unavailable" || state == "connected" {
		return whatsAppResponse(state), nil
	}
	if !s.mu.TryLock() {
		return nil, huma.Error429TooManyRequests("Aguarde a solicitação de pareamento em andamento.")
	}
	defer s.mu.Unlock()
	if time.Since(s.lastPair) < whatsAppPairMinInterval {
		return nil, huma.Error429TooManyRequests("Aguarde alguns segundos para pedir outro código.")
	}
	s.lastPair = time.Now()

	res, ok := s.call(ctx, "connect")
	if !ok {
		return nil, huma.Error502BadGateway("Não foi possível solicitar o QR do WhatsApp.")
	}
	if res.Instance.State == "open" {
		return whatsAppResponse("connected"), nil
	}

	out := whatsAppResponse("pairing")
	encoded := res.Base64
	if encoded == "" {
		encoded = res.QRCode.Base64
	}
	if qr := whatsAppQRDataURL(encoded); qr != "" {
		now := time.Now()
		expiresAt := now.Add(whatsAppQRDisplayDuration)
		if providerExpiry, err := time.Parse(time.RFC3339Nano, res.QRExpiresAt); err == nil && providerExpiry.Before(expiresAt) {
			expiresAt = providerExpiry
		}
		if expiresAt.After(now) {
			out.Body.QR = qr
			out.Body.QRExpiresAt = expiresAt.UTC().Format(time.RFC3339Nano)
		}
	}
	return out, nil
}

func whatsAppQRDataURL(value string) string {
	encoded := strings.TrimPrefix(value, whatsAppQRPrefix)
	if len(encoded) == 0 || len(encoded) > whatsAppQRLimit {
		return ""
	}
	data, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || base64.StdEncoding.EncodeToString(data) != encoded {
		return ""
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > whatsAppQRMaxSide || cfg.Height > whatsAppQRMaxSide {
		return ""
	}
	return whatsAppQRPrefix + encoded
}
