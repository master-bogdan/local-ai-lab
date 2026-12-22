package models_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/master-bogdan/local-ai-lab/internal/comfy"
	"github.com/master-bogdan/local-ai-lab/internal/hardware"
	"github.com/master-bogdan/local-ai-lab/internal/models"
)

func TestReadmeListsEveryModelAndImagePack(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, section, ok := strings.Cut(string(data), "\n## Models\n")
	if !ok {
		t.Fatal("README is missing the Models section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	var listed, available []string
	for line := range strings.Lines(section) {
		// Model and pack IDs are the first cell of each catalog row.
		if row, ok := strings.CutPrefix(line, "| `"); ok {
			name, _, _ := strings.Cut(row, "`")
			listed = append(listed, name)
		}
	}
	for _, model := range models.Recommend(hardware.Report{}, models.Custom) {
		available = append(available, model.Name)
	}
	for _, pack := range comfy.Catalog() {
		available = append(available, pack.Name)
	}
	slices.Sort(listed)
	slices.Sort(available)
	if !slices.Equal(listed, available) {
		t.Fatalf("README model and pack IDs = %v, want %v", listed, available)
	}
}
