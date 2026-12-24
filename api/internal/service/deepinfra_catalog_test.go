package service

import (
	"testing"

	"github.com/enjoydarts/sifto/api/internal/repository"
)

func TestDeepInfraCatalogOnlyOffersChatModels(t *testing.T) {
	models := DeepInfraSnapshotsToCatalogModels([]repository.DeepInfraModelSnapshot{
		{ModelID: "vendor/Video", TagsJSON: []byte(`["video-gen"]`)},
		{ModelID: "vendor/Embedding", TagsJSON: []byte(`["embed"]`)},
		{ModelID: "vendor/Multimodal", TagsJSON: []byte(`["chat","vision"]`)},
		{ModelID: "vendor/Legacy"},
	})
	if len(models) != 2 || models[0].ID != DeepInfraAliasModelID("vendor/Multimodal") || models[1].ID != DeepInfraAliasModelID("vendor/Legacy") {
		t.Fatalf("unexpected selectable DeepInfra models: %+v", models)
	}
}
