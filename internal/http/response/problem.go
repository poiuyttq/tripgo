package response

import (
	api "github.com/poiuyttq/tripgo/internal/generated"
	"github.com/poiuyttq/tripgo/internal/http/problemtype"
)

func domainProblem(status int32, code, title, detail, instance string) api.Problem {
	return api.Problem{
		Type:     problemtype.URI(code),
		Title:    title,
		Status:   status,
		Code:     code,
		Detail:   &detail,
		Instance: &instance,
	}
}
