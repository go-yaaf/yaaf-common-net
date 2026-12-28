package test

import (
	"net/http"
	"testing"

	"github.com/go-yaaf/yaaf-common-net/examples/rest_server/hero"
	exmodel "github.com/go-yaaf/yaaf-common-net/examples/rest_server/model"
	"github.com/go-yaaf/yaaf-common-net/examples/rest_server/sample"
	"github.com/go-yaaf/yaaf-common-net/examples/web_socket_server/airplane_config"
	"github.com/go-yaaf/yaaf-common-net/examples/web_socket_server/www"
	"github.com/go-yaaf/yaaf-common-net/model"
	"github.com/go-yaaf/yaaf-common-net/utils"
	"github.com/go-yaaf/yaaf-common-net/web"
	"github.com/go-yaaf/yaaf-common/entity"
	"github.com/stretchr/testify/require"
)

func TestRestServerExampleEndpoints(t *testing.T) {
	tu, err := utils.TokenUtils().WithSecrets(secret, signing)
	require.NoError(t, err)

	apiKey, err := tu.CreateApiKey("rest-server-example")
	require.NoError(t, err)

	salesToken, err := tu.CreateToken(&model.TokenData{
		SubjectId:   "sales-user",
		SubjectType: 1,
		SubjectRole: exmodel.Roles.SALES,
		Status:      1,
		ExpiresIn:   int64(entity.Now() + 1000*60*10),
	})
	require.NoError(t, err)

	financeToken, err := tu.CreateToken(&model.TokenData{
		SubjectId:   "finance-user",
		SubjectType: 1,
		SubjectRole: exmodel.Roles.FINANCE,
		Status:      1,
		ExpiresIn:   int64(entity.Now() + 1000*60*10),
	})
	require.NoError(t, err)

	srv := web.NewWebServer().
		WithAPIVersion("1.0.1").
		WithSecrets(secret, signing).
		WithAppName("rest-server-example").
		AddRESTEndpoints(hero.NewListOfHeroEndPoints()...).
		AddRESTEndpoints(sample.NewListOfSampleEndPoints()...)

	// GET /v1/hero/heroes/export/csv (Skip: TOKEN) returns 200 with "anonymous" without auth
	w := performReq(srv.Handler(), http.MethodGet, "/v1/hero/heroes/export/csv", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"anonymous"`)

	// GET /v1/hero/heroes/logo/1 (Skip: APIKEY) returns 401 without token and 200 with token only
	w = performReq(srv.Handler(), http.MethodGet, "/v1/hero/heroes/logo/1", nil)
	require.Equal(t, http.StatusUnauthorized, w.Code)
	w = performReq(srv.Handler(), http.MethodGet, "/v1/hero/heroes/logo/1", map[string]string{
		"X-ACCESS-TOKEN": salesToken,
	})
	require.Equal(t, http.StatusOK, w.Code)

	// GET /v1/hero/heroes/1 (Role: Roles.FINANCE) returns 401 for SALES and 200 for FINANCE
	w = performReq(srv.Handler(), http.MethodGet, "/v1/hero/heroes/1", map[string]string{
		"X-API-KEY":      apiKey,
		"X-ACCESS-TOKEN": salesToken,
	})
	require.Equal(t, http.StatusUnauthorized, w.Code)
	w = performReq(srv.Handler(), http.MethodGet, "/v1/hero/heroes/1", map[string]string{
		"X-API-KEY":      apiKey,
		"X-ACCESS-TOKEN": financeToken,
	})
	require.Equal(t, http.StatusOK, w.Code)

	// PUT /v1/hero/heroes (Role: Roles.SUPPORT + Roles.SALES) returns 200 for SALES
	w = performReq(srv.Handler(), http.MethodPut, "/v1/hero/heroes", map[string]string{
		"X-API-KEY":      apiKey,
		"X-ACCESS-TOKEN": salesToken,
	})
	require.Equal(t, http.StatusOK, w.Code)

	// GET /v1/sample/accounts and /v1/sample/users return 403 without API key and 200 with valid auth
	for _, p := range []string{"/v1/sample/accounts", "/v1/sample/users"} {
		w = performReq(srv.Handler(), http.MethodGet, p, nil)
		require.Equal(t, http.StatusForbidden, w.Code)

		w = performReq(srv.Handler(), http.MethodGet, p, map[string]string{
			"X-API-KEY":      apiKey,
			"X-ACCESS-TOKEN": salesToken,
		})
		require.Equal(t, http.StatusOK, w.Code)
	}
}

func TestWebSocketServerExampleEndpoints(t *testing.T) {
	srv := web.NewWebServer().
		WithAPIVersion("1.0.1").
		WithSecrets(secret, signing).
		WithAppName("websocket-server-example").
		AddWebSocketEndpoints(airplane_config.NewAirplanesSocketEndPoint()).
		AddRESTEndpoints(www.NewListOfHtmlEndPoints()...)

	srv.Engine().LoadHTMLGlob("../examples/web_socket_server/templates/*.html")

	require.NotNil(t, srv.WebSocketRegistry("airplanes"))

	w := performReq(srv.Handler(), http.MethodGet, "/ui/index.html", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "/v1/ws/airplanes")
	require.Contains(t, w.Body.String(), "OpenSky Live Planes Demo")
}
