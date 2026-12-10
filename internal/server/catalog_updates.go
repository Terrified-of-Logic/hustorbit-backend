package server

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"

	"hustorbit-backend/internal/store"
)

func (a *api) adminUpdate(c *gin.Context) {
	var input struct {
		Kind        string            `json:"kind"`
		Files       []json.RawMessage `json:"files"`
		Commit      bool              `json:"commit"`
		PreviewHash string            `json:"previewHash"`
	}
	if !readJSONLimit(c, &input, 16<<20) {
		return
	}
	if len(input.Files) == 0 || len(input.Files) > 500 {
		validationError(c, "files", "请提供 1–500 份内容")
		return
	}
	drafts := []store.CatalogItem{}
	seen := map[string]bool{}
	for _, file := range input.Files {
		id, encoded, err := validatedCatalogPayload(input.Kind, file)
		if err != nil {
			validationError(c, "files", err.Error())
			return
		}
		if seen[id] {
			validationError(c, "files", "更新批次内的内容 ID 不可重复")
			return
		}
		seen[id] = true
		drafts = append(drafts, store.CatalogItem{ID: id, Payload: encoded})
	}
	items, hash, err := a.store.BatchCatalogDrafts(c.Request.Context(), currentUser(c).Username, input.Kind, drafts, input.Commit, input.PreviewHash)
	if !a.adminError(c, err) {
		c.JSON(http.StatusOK, gin.H{"items": items, "previewHash": hash, "committed": input.Commit})
	}
}
