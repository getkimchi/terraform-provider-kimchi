package kimchiapi

import (
	"encoding/json"
	"errors"
)

func decodeRoleBindingPage(body []byte) ([]RoleBinding, int, string, error) {
	var payload struct {
		Bindings []RoleBinding `json:"roleBindings"`
		NextPage struct {
			Cursor string `json:"cursor"`
		} `json:"nextPage"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, 0, "", errors.New("cannot decode role bindings response: " + err.Error())
	}
	for _, binding := range payload.Bindings {
		if binding.ID == "" {
			return nil, 0, "", errors.New("a role binding did not contain an id")
		}
	}
	return payload.Bindings, len(payload.Bindings), payload.NextPage.Cursor, nil
}
