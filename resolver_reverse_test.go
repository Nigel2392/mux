package mux_test

import (
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	mux "github.com/Nigel2392/mux/v2"
)

var errResolverReverseArgs = errors.New("expected collection and asset")

type roundTripAssetResolver struct {
	kind  string
	bases []string
	args  [][]any
}

func (*roundTripAssetResolver) ServeHTTP(http.ResponseWriter, *http.Request) {}

func (r *roundTripAssetResolver) Reverse(base string, args ...any) (string, error) {
	r.bases = append(r.bases, base)
	r.args = append(r.args, slices.Clone(args))
	if len(args) != 2 {
		return "", errResolverReverseArgs
	}
	collection, collectionOK := args[0].(string)
	asset, assetOK := args[1].(string)
	if !collectionOK || !assetOK {
		return "", errResolverReverseArgs
	}
	return base + r.kind + "/" + collection + "/" + asset, nil
}

func (r *roundTripAssetResolver) Match(_ mux.Variables, remainder []string) (bool, mux.Variables) {
	if len(remainder) != 3 || remainder[0] != r.kind {
		return false, nil
	}
	return true, mux.Variables{"kind": {r.kind}, "asset": remainder[1:]}
}

func TestMuxReverseResolverRoundTrip(t *testing.T) {
	router := mux.New()
	account := router.Get("/accounts/<<regex:account:[a-z]+>>", nil, "account")
	site := account.Get("/sites/<<int:site>>", nil, "site")
	docs := &roundTripAssetResolver{kind: "docs"}
	media := &roundTripAssetResolver{kind: "media"}
	docsRoute := site.Get("/assets/*", docs, "docs")
	mediaRoute := site.Get("/assets/<<glob:rest>>", media, "media")

	const base = "/accounts/acme/sites/42/assets/"
	for _, tc := range []struct {
		name       string
		collection string
		file       string
		resolver   *roundTripAssetResolver
		route      *mux.Route
	}{
		{"account:site:docs", "guides", "intro.md", docs, docsRoute},
		{"account:site:media", "images", "icon.svg", media, mediaRoute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, err := router.Reverse(tc.name, "acme", 42, tc.collection, tc.file)
			wantURL := base + strings.Join([]string{tc.resolver.kind, tc.collection, tc.file}, "/")
			if err != nil || url != wantURL {
				t.Fatalf("Reverse() = %q, %v; want %q", url, err, wantURL)
			}

			t.Log("wantURL", wantURL)

			if !slices.Equal(tc.resolver.bases, []string{base}) || len(tc.resolver.args) != 1 ||
				!slices.Equal(tc.resolver.args[0], []any{tc.collection, tc.file}) {
				t.Fatalf("resolver received bases %v and arguments %v", tc.resolver.bases, tc.resolver.args)
			}
			got, vars := router.Match(mux.GET, url)
			wantVars := mux.Variables{
				"account": {"acme"},
				"site":    {"42"},
				"kind":    {tc.resolver.kind},
				"asset":   {tc.collection, tc.file},
			}
			if got != tc.route || !maps.EqualFunc(vars, wantVars, slices.Equal[[]string]) {
				t.Fatalf("Match(%q) = %p, %v; want %p, %v", url, got, vars, tc.route, wantVars)
			}
		})
	}

	t.Run("resolver error", func(t *testing.T) {
		docsCalls, mediaCalls := len(docs.args), len(media.args)
		url, err := router.Reverse("account:site:media", "acme", 42, "missing-file")
		if url != "" || !errors.Is(err, errResolverReverseArgs) {
			t.Fatalf("Reverse() = %q, %v; want empty URL and resolver error", url, err)
		}
		if len(docs.args) != docsCalls || !slices.Equal(media.bases[mediaCalls:], []string{base}) ||
			len(media.args) != mediaCalls+1 || !slices.Equal(media.args[mediaCalls], []any{"missing-file"}) {
			t.Fatalf("unexpected reverse calls: docs %v, media %v %v", docs.args, media.bases, media.args)
		}
	})
}
