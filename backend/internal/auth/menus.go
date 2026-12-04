package auth

import (
	_ "embed"
	"encoding/json"
)

//go:embed menus.json
var menuCatalog []byte

func TopMenus() []string {
	return append([]string(nil), administratorPermissions...)
}

func UserMenus(permissions []string) ([]json.RawMessage, error) {
	var catalog map[string]json.RawMessage
	if err := json.Unmarshal(menuCatalog, &catalog); err != nil {
		return nil, err
	}
	menus := make([]json.RawMessage, 0, len(permissions))
	for _, permission := range permissions {
		if menu := catalog[permission]; menu != nil {
			menus = append(menus, menu)
		}
	}
	return menus, nil
}
