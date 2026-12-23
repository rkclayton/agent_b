package credential

import (
	"errors"
	"slices"
	"strings"
)

const (
	googleShared    = "https://www.googleapis.com"
	googleScopeBase = "https://www.googleapis.com/auth/"
)

// googleServices are the services the sign-in form offers: the address each answers at and the
// scope of its read-only and its full access.
var googleServices = []struct{ name, origin, read, full string }{
	{"gmail", "https://gmail.googleapis.com", "gmail.readonly", "gmail.modify"},
	{"calendar", googleShared, "calendar.readonly", "calendar"},
	{"drive", googleShared, "drive.readonly", "drive"},
}

// googleScopeOrigins are the addresses of services asked for by a typed scope.
var googleScopeOrigins = map[string]string{
	"gmail": "https://gmail.googleapis.com", "spreadsheets": "https://sheets.googleapis.com", "documents": "https://docs.googleapis.com",
	"presentations": "https://slides.googleapis.com", "tasks": "https://tasks.googleapis.com", "contacts": "https://people.googleapis.com",
}

// GoogleAccess turns the form's choices ("read" or "full" by service) and any typed scopes into
// the scopes to ask for and the addresses they work on (item 3co). openid and email are always
// asked for: the sign-in reads which account it is.
func GoogleAccess(services map[string]string, typed []string) ([]string, []string, error) {
	var scopes, origins []string
	add := func(list *[]string, value string) {
		if !slices.Contains(*list, value) {
			*list = append(*list, value)
		}
	}
	for _, service := range googleServices {
		switch services[service.name] {
		case "":
			continue
		case "read":
			add(&scopes, googleScopeBase+service.read)
		case "full":
			add(&scopes, googleScopeBase+service.full)
		default:
			return nil, nil, &FieldError{"services", errors.New("Choose Read only or Full.")}
		}
		add(&origins, service.origin)
	}
	for _, scope := range typed {
		add(&scopes, scope)
		short, api := strings.CutPrefix(scope, googleScopeBase)
		if !api {
			continue
		}
		name, _, _ := strings.Cut(short, ".")
		if origin := googleScopeOrigins[name]; origin != "" {
			add(&origins, origin)
		} else if !strings.HasPrefix(name, "userinfo") {
			add(&origins, googleShared)
		}
	}
	if len(origins) == 0 {
		return nil, nil, &FieldError{"services", errors.New("Choose at least one service.")}
	}
	return append([]string{"openid", "email"}, slices.DeleteFunc(scopes, func(scope string) bool { return scope == "openid" || scope == "email" })...), origins, nil
}
