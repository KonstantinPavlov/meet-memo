package gateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseRoutes(t *testing.T) {
	t.Run("valid routes sorted by prefix length descending", func(t *testing.T) {
		cfgs := []RouteConfig{
			{Path: "/api", Upstream: "http://api:8080"},
			{Path: "  /api/v1/users  ", Upstream: "https://users.internal:9000"},
			{Path: "/api/v1", Upstream: "http://v1:8081"},
		}

		routes, err := ParseRoutes(cfgs)
		assert.NoError(t, err)
		assert.Len(t, routes, 3)

		assert.Equal(t, "/api/v1/users", routes[0].Prefix)
		assert.Equal(t, "https://users.internal:9000", routes[0].Upstream.String())

		assert.Equal(t, "/api/v1", routes[1].Prefix)
		assert.Equal(t, "http://v1:8081", routes[1].Upstream.String())

		assert.Equal(t, "/api", routes[2].Prefix)
		assert.Equal(t, "http://api:8080", routes[2].Upstream.String())
	})

	t.Run("empty config slice", func(t *testing.T) {
		routes, err := ParseRoutes(nil)
		assert.NoError(t, err)
		assert.Empty(t, routes)
	})

	errorCases := []struct {
		name string
		cfgs []RouteConfig
	}{
		{
			name: "empty path",
			cfgs: []RouteConfig{{Path: "", Upstream: "http://localhost:8080"}},
		},
		{
			name: "whitespace only path",
			cfgs: []RouteConfig{{Path: "   ", Upstream: "http://localhost:8080"}},
		},
		{
			name: "root slash only",
			cfgs: []RouteConfig{{Path: "/", Upstream: "http://localhost:8080"}},
		},
		{
			name: "missing leading slash",
			cfgs: []RouteConfig{{Path: "api/v1", Upstream: "http://localhost:8080"}},
		},
		{
			name: "trailing slash",
			cfgs: []RouteConfig{{Path: "/api/v1/", Upstream: "http://localhost:8080"}},
		},
		{
			name: "duplicate paths",
			cfgs: []RouteConfig{
				{Path: "/api", Upstream: "http://localhost:8080"},
				{Path: " /api ", Upstream: "http://localhost:8081"},
			},
		},
		{
			name: "invalid upstream url",
			cfgs: []RouteConfig{{Path: "/api", Upstream: "http://[::1"}},
		},
		{
			name: "missing host in upstream",
			cfgs: []RouteConfig{{Path: "/api", Upstream: "http://"}},
		},
		{
			name: "unsupported scheme ftp",
			cfgs: []RouteConfig{{Path: "/api", Upstream: "ftp://files.local"}},
		},
		{
			name: "missing scheme",
			cfgs: []RouteConfig{{Path: "/api", Upstream: "localhost:8080"}},
		},
		{
			name: "upstream contains userinfo",
			cfgs: []RouteConfig{{Path: "/api", Upstream: "http://user:pass@localhost:8080"}},
		},
	}

	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			routes, err := ParseRoutes(tc.cfgs)
			assert.Error(t, err)
			assert.Nil(t, routes)
		})
	}
}

func TestMatch(t *testing.T) {
	routes, err := ParseRoutes([]RouteConfig{
		{Path: "/api", Upstream: "http://api:8080"},
		{Path: "/api/v1", Upstream: "http://v1:8081"},
	})
	assert.NoError(t, err)

	tests := []struct {
		name           string
		requestPath    string
		wantMatched    bool
		wantPrefix     string
		wantTrimmedURL string
	}{
		{
			name:           "exact match short prefix",
			requestPath:    "/api",
			wantMatched:    true,
			wantPrefix:     "/api",
			wantTrimmedURL: "/",
		},
		{
			name:           "exact match with trailing slash cleaned",
			requestPath:    "/api/",
			wantMatched:    true,
			wantPrefix:     "/api",
			wantTrimmedURL: "/",
		},
		{
			name:           "exact match longer prefix wins",
			requestPath:    "/api/v1",
			wantMatched:    true,
			wantPrefix:     "/api/v1",
			wantTrimmedURL: "/",
		},
		{
			name:           "subpath under longer prefix",
			requestPath:    "/api/v1/users/42",
			wantMatched:    true,
			wantPrefix:     "/api/v1",
			wantTrimmedURL: "/users/42",
		},
		{
			name:           "subpath under shorter prefix",
			requestPath:    "/api/health",
			wantMatched:    true,
			wantPrefix:     "/api",
			wantTrimmedURL: "/health",
		},
		{
			name:           "partial segment name does not match",
			requestPath:    "/apiv2/users",
			wantMatched:    false,
		},
		{
			name:           "path traversal resolved by path.Clean",
			requestPath:    "/api/v1/../other",
			wantMatched:    true,
			wantPrefix:     "/api",
			wantTrimmedURL: "/other",
		},
		{
			name:        "unrelated path",
			requestPath: "/healthz",
			wantMatched: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			route, trimmedPath, ok := Match(routes, tt.requestPath)
			assert.Equal(t, tt.wantMatched, ok)
			if tt.wantMatched {
				assert.Equal(t, tt.wantPrefix, route.Prefix)
				assert.Equal(t, tt.wantTrimmedURL, trimmedPath)
			} else {
				assert.Empty(t, trimmedPath)
			}
		})
	}
}
