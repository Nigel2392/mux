package mux_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	mux "github.com/Nigel2392/mux/v2"
)

func TestReverseArgs(t *testing.T) {
	router := mux.New()
	org := router.Get("/orgs/<<id>>", nil)
	team := org.Get("/<<regex:code:[a-z]+>>/teams/<<int:id>>", nil)
	chooser := team.Get("/chooser", nil)
	create := chooser.Get("/create", handler)

	const listURL = "/orgs/acme/blue/teams/42/chooser/list/"
	chooser.HandleFunc(mux.GET, "/list", func(w http.ResponseWriter, r *http.Request) {
		args, err := mux.ReverseArgs(r)
		if err != nil || !slices.Equal(args, []any{"acme", "blue", "42"}) {
			t.Errorf("ReverseArgs(request) = %v, %v", args, err)
		} else if path, err := mux.RouteFromContext(r.Context()).Path.Reverse(args...); err != nil || path != listURL {
			t.Errorf("Reverse() = %q, %v; want %q", path, err, listURL)
		}

		args, err = mux.ReverseArgs(create, mux.Vars(r))
		if err != nil {
			t.Errorf("ReverseArgs(target route) failed: %v", err)
		} else if path, err := create.Path.Reverse(args...); err != nil || path != "/orgs/acme/blue/teams/42/chooser/create/" {
			t.Errorf("Reverse(target route) = %q, %v", path, err)
		}

		args, err = mux.ReverseArgs(r, mux.Variables{"id": {"other", "7"}, "code": {"green"}})
		if err != nil || !slices.Equal(args, []any{"other", "green", "7"}) {
			t.Errorf("ReverseArgs(request with override) = %v, %v", args, err)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	out := httptest.NewRecorder()
	router.ServeHTTP(out, httptest.NewRequest(mux.GET, listURL, nil))
	if out.Code != http.StatusNoContent {
		t.Fatalf("GET %s returned %d", listURL, out.Code)
	}
}

func TestReverseArgsDetachedRouteAndErrors(t *testing.T) {
	detached := mux.NewRoute(mux.GET, "/items/<<int:id>>", handler)
	if args, err := mux.ReverseArgs(detached, mux.Variables{"id": {"42"}}); err != nil || !slices.Equal(args, []any{"42"}) {
		t.Fatalf("ReverseArgs(detached route) = %v, %v", args, err)
	}
	for _, tt := range []struct {
		name  string
		input any
		vars  []mux.Variables
		want  error
	}{
		{"unmatched request", httptest.NewRequest(mux.GET, "/", nil), nil, mux.ErrRouteNotFound},
		{"nil request", (*http.Request)(nil), nil, mux.ErrRouteNotFound},
		{"nil route", (*mux.Route)(nil), nil, mux.ErrRouteNotFound},
		{"wrong type", "/", nil, mux.ErrRouteNotFound},
		{"missing capture", detached, nil, mux.ErrNotEnoughVariables},
		{"multiple maps", detached, []mux.Variables{{}, {}}, mux.ErrTooManyVariables},
		{"glob", mux.NewRoute(mux.GET, "/items/*", handler), nil, mux.ErrInvalidMatcherArg},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if args, err := mux.ReverseArgs(tt.input, tt.vars...); args != nil || !errors.Is(err, tt.want) {
				t.Fatalf("ReverseArgs() = %v, %v; want nil, %v", args, err, tt.want)
			}
		})
	}
}
