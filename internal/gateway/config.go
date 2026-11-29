package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httputil"
	"time"

	"github.com/KonstantinPavlov/meet-memo/internal/api"
	"github.com/KonstantinPavlov/meet-memo/internal/identity"
	"github.com/KonstantinPavlov/meet-memo/internal/logger"
	"github.com/labstack/echo/v5"
)

type Config struct {
	Routes  []Route
	Token   string
	Timeout time.Duration
}

type Proxy struct {
	routes []Route
	token  string
	log    *logger.Logger
	rp     *httputil.ReverseProxy
}

type target struct {
	route Route
	rest  string
}

type targetKey struct{}

func New(cfg Config, l *logger.Logger) *Proxy {
	p := &Proxy{routes: cfg.Routes, token: cfg.Token, log: l}
	p.rp = &httputil.ReverseProxy{
		Rewrite: p.rewrite,
		Transport: &http.Transport{
			ResponseHeaderTimeout: cfg.Timeout,
			MaxIdleConns:          100,
			MaxConnsPerHost:       10,
			IdleConnTimeout:       90 * time.Second,
		},
		ErrorHandler: p.errorHandler,
	}
	return p
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.serve(w, r)
}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) bool {
	route, rest, ok := Match(p.routes, r.URL.Path)
	if !ok {
		writeError(w, http.StatusNotFound, "not_found", "route not found")
		return false
	}
	p.rp.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), targetKey{}, target{route, rest})))
	return true
}

func (p *Proxy) rewrite(pr *httputil.ProxyRequest) {
	t, _ := pr.In.Context().Value(targetKey{}).(target)
	id, _ := identity.From(pr.In.Context())

	h := pr.Out.Header
	h.Del("Authorization")

	h.Del(api.HeaderToken)
	h.Del(api.HeaderUserSource)

	h.Set(api.HeaderToken, p.token)
	h.Set(api.HeaderUserSource, id.Source)
	h.Set(api.HeaderUserID, id.ExternalID)

	pr.Out.URL.Path = t.rest
	pr.Out.URL.RawPath = ""
	pr.SetURL(t.route.Upstream)
	pr.SetXForwarded()
}

func (p *Proxy) errorHandler(w http.ResponseWriter, r *http.Request, err error) {
	status, code, message := http.StatusBadGateway, "bad_gateway", "service not avaliable"
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		status, code, message = http.StatusGatewayTimeout, "gateway_timeout", "service not response"
	}
	p.log.Error("proxy request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	writeError(w, status, code, message)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(
		api.ErrorBody{
			Error: api.ErrorDetail{Code: code, Message: message},
		},
	)
}

//echo integration
func (p *Proxy) Register(e *echo.Echo, mv echo.MiddlewareFunc) {
	h := p.echoHandler()
	e.Any("/", h, mv)
	e.Any("/*", h, mv)
}

func (p *Proxy) echoHandler() echo.HandlerFunc {
	return func(c *echo.Context) error {
		if !p.serve(c.Response(), c.Request()) {
			return nil
		}
		return nil
	}
}
