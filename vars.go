package mux

import (
	"fmt"
	"net/http"
	"strconv"
)

type Variables map[string][]string

func (v Variables) Get(key string) string {
	value, _ := v.GetOK(key)
	return value
}

func (v Variables) GetOK(key string) (string, bool) {
	values := v[key]
	if len(values) == 0 {
		return "", false
	}
	return values[0], true
}

func (v Variables) GetAll(key string) []string { return v[key] }

func (v Variables) GetAllOK(key string) ([]string, bool) {
	values, ok := v[key]
	return values, ok
}

func (v Variables) GetInt(key string) int {
	number, _ := strconv.Atoi(v.Get(key))
	return number
}

func (v Variables) Len() int { return len(v) }

func (v Variables) Set(key, value string) bool {
	_, exists := v[key]
	v[key] = append(v[key], value)
	return !exists
}

func makeVariables(route *Route, values []string, offset int) Variables {
	if len(values) == 0 {
		return nil
	}
	vars := make(Variables, len(values))
	names := route.names[offset:]
	parts := route.Path.Path
	for i, value := range values {
		if i == len(names)-1 && len(parts) != 0 && parts[len(parts)-1].IsGlob &&
			!parts[len(parts)-1].IsVariable && route.segments[len(route.segments)-1].Flags().Has(M_CAPTURE) {
			// The v1 bare glob exposes the remaining segments under its own key.
			vars[names[i]] = route.Path.splitRemainder(value)
		} else {
			vars.Set(names[i], value)
		}
	}
	return vars
}

// ReverseArgs returns captures in the order expected by PathInfo.Reverse.
// Pass a target route and its variables or a request with a matched route.
// If the optional variable map is omitted, a request supplies its captures.
// Supply glob arguments explicitly when calling PathInfo.Reverse.
func ReverseArgs(routeOrRequest any, vars ...Variables) ([]any, error) {
	if len(vars) > 1 {
		return nil, fmt.Errorf("%w: expected at most one variable map", ErrTooManyVariables)
	}

	var route *Route
	var captures Variables

	switch r := routeOrRequest.(type) {
	case *http.Request:
		if r == nil {
			return nil, ErrRouteNotFound
		}
		route = RouteFromContext(r.Context())
		if len(vars) == 0 {
			captures = Vars(r)
		}
	case *Route:
		route = r
	default:
		return nil, fmt.Errorf(
			"wrong type, expected *Route or *http.Request, got %T: %w",
			r, ErrRouteNotFound,
		)
	}

	if route == nil || route.Path == nil {
		return nil, ErrRouteNotFound
	}

	if len(vars) == 1 {
		captures = vars[0]
	}

	used := make(map[string]int)
	var args []any

	for _, path := range route.Path.ancestors() {
		matchers, err := path.boundMatchers()
		if err != nil {
			return nil, err
		}
		for i, matcher := range matchers {
			if isGlobSegment(path.Path[i], matcher) {
				return nil, fmt.Errorf("%w: glob arguments must be supplied explicitly", ErrInvalidMatcherArg)
			}
			if !matcher.Flags().Has(M_CAPTURE) || matcher.Flags().Has(M_IMPLICIT) {
				continue
			}

			name := matcher.Name()
			values := captures.GetAll(name)
			n := used[name]
			if n >= len(values) {
				return nil, fmt.Errorf("%w: %s", ErrNotEnoughVariables, name)
			}

			args = append(args, values[n])
			used[name]++
		}
	}
	return args, nil
}
