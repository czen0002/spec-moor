package contract

import (
	"strconv"
	"strings"
)

// ResponseDeclaration describes one exact, ranged or default response.
// MediaTypes is in Contract declaration order.
type ResponseDeclaration struct {
	Key        string
	MediaTypes []string
}

// ResponseSelection carries the wire status separately from its declaration.
// An empty declaration key means the wire status is undeclared.
type ResponseSelection struct {
	Status      int
	Declaration ResponseDeclaration
}

// ResponseDeclaration resolves an exact status, its range, then default.
func (o Operation) ResponseDeclaration(status int) ResponseDeclaration {
	var declaration ResponseDeclaration
	if validResponseStatus(status) {
		declaration = o.responseByKey(strconv.Itoa(status))
		if declaration.Key == "" {
			declaration = o.responseByKey(strconv.Itoa(status/100) + "XX")
		}
		if declaration.Key == "" {
			declaration = o.responseByKey("default")
		}
	}
	return declaration
}

// SelectResponse chooses the wire status. A zero Rule or preferred status
// indicates that the caller did not supply it. Automatic selection skips 1xx statuses.
func (o Operation) SelectResponse(ruleStatus, preferredStatus int) (ResponseSelection, bool) {
	if ruleStatus != 0 {
		if !validResponseStatus(ruleStatus) {
			return ResponseSelection{}, false
		}
		return o.responseSelection(ruleStatus), true
	}
	if preferred := o.ResponseDeclaration(preferredStatus); preferredStatus >= 200 && preferred.Key != "" && preferred.Key != "default" {
		return ResponseSelection{Status: preferredStatus, Declaration: preferred}, true
	}
	var success, concrete int
	if o.responses != nil {
		for key := range *o.responses {
			status, err := strconv.Atoi(key)
			if err != nil || !validResponseStatus(status) || status/100 == 1 || key != strconv.Itoa(status) {
				continue
			}
			if concrete == 0 || status < concrete {
				concrete = status
			}
			if status/100 == 2 && (success == 0 || status < success) {
				success = status
			}
		}
	}
	switch {
	case success != 0:
		return o.responseSelection(success), true
	case o.responseByKey("2XX").Key != "", o.responseByKey("default").Key != "":
		return o.responseSelection(200), true
	case concrete != 0:
		return o.responseSelection(concrete), true
	default:
		return ResponseSelection{}, false
	}
}

func (o Operation) responseSelection(status int) ResponseSelection {
	return ResponseSelection{Status: status, Declaration: o.ResponseDeclaration(status)}
}

func (o Operation) responseByKey(key string) ResponseDeclaration {
	if o.responses == nil {
		return ResponseDeclaration{}
	}
	return cloneResponseDeclaration((*o.responses)[key])
}

func validResponseStatus(status int) bool {
	return status >= 100 && status <= 599
}

// ResponseAllowsBody reports whether this Operation and wire status permit a body.
func (o Operation) ResponseAllowsBody(status int) bool {
	return o.Method() != "HEAD" && StatusAllowsResponseBody(status)
}

// StatusAllowsResponseBody reports whether the status permits a response body.
func StatusAllowsResponseBody(status int) bool {
	return status/100 != 1 && status != 204 && status != 205 && status != 304
}

func responseKey(key string) string {
	if len(key) == 3 && strings.EqualFold(key[1:], "XX") {
		return strings.ToUpper(key)
	}
	return key
}
