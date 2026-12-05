package gateway

import (
	"fmt"
	"net/url"
	"path"
	"sort"
	"strings"
)

type RouteConfig struct {
	Path     string `yaml:"path"`
	Upstream string `yaml:"upstream"`
}

type Route struct {
	Prefix   string
	Upstream *url.URL
}

func ParseRoutes(cfgs []RouteConfig) ([]Route, error) {
	routes := make([]Route, 0, len(cfgs)) // 0 — начальная длина, len(cfgs) — capacity
	seen := make(map[string]bool, len(cfgs))
	for _, cfg := range cfgs {
		p := strings.TrimSpace(cfg.Path)
		if p == "" || !strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
			return nil, fmt.Errorf("route path %q must start with / and have no trailing /", cfg.Path)
		}
		if seen[p] {
			return nil, fmt.Errorf("duplicate route path %q", p)
		}
		seen[p] = true
		up, err := url.Parse(cfg.Upstream)
		if err != nil || up.Host == "" || (up.Scheme != "http" && up.Scheme != "https") || up.User != nil {
			return nil, fmt.Errorf("route %q has invalid upstream %q", p, cfg.Upstream)
		}
		routes = append(routes, Route{Prefix: p, Upstream: up})
	}
	sort.Slice(routes, func(i, j int) bool { return len(routes[i].Prefix) > len(routes[j].Prefix) })
	return routes, nil
}

func Match(routes []Route, p string) (Route, string, bool) {
	p = path.Clean(p)
	for _, r := range routes {
		if p == r.Prefix {
			return r, "/", true
		}
		if strings.HasPrefix(p, r.Prefix+"/") {
			return r, p[len(r.Prefix):], true
		}
	}
	return Route{}, "", false
}
