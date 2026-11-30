package main

import (
	"encoding/json"
	"fmt"

	"github.com/murongruolan/picohop/internal/app"
)

func (a *API) GetBatchNodeEdit(ids []string) (app.BatchNodeEditView, error) {
	if a.app == nil {
		return app.BatchNodeEditView{}, fmt.Errorf("应用尚未就绪")
	}
	return a.app.GetBatchNodeEdit(ids)
}

func (a *API) UpdateNodesBatch(ids []string, changes map[string]json.RawMessage) (int, error) {
	if a.app == nil {
		return 0, fmt.Errorf("应用尚未就绪")
	}
	return a.app.UpdateNodesBatch(ids, changes)
}
