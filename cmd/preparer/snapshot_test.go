package main

import (
	"strings"
	"testing"
)

func TestSnapshotFiles(t *testing.T) {
	var m hubModel
	for _, n := range []string{"config.json", "tokenizer.json", "model.safetensors", "training_args.bin", "nested/bad.safetensors", "model.safetensors.index.json"} {
		m.Siblings = append(m.Siblings, struct {
			Filename string `json:"rfilename"`
		}{n})
	}
	f, e := snapshotFiles(m)
	if e != nil {
		t.Fatal(e)
	}
	all := strings.Join(f, ",")
	if strings.Contains(all, "training_args") || strings.Contains(all, "nested/") {
		t.Fatalf("unexpected file: %s", all)
	}
	if !strings.Contains(all, "model.safetensors") {
		t.Fatal(all)
	}
}
func TestSnapshotFilesRequiresWeightsAndTokenizer(t *testing.T) {
	var m hubModel
	m.Siblings = append(m.Siblings, struct {
		Filename string `json:"rfilename"`
	}{"config.json"})
	if _, e := snapshotFiles(m); e == nil {
		t.Fatal("expected validation error")
	}
}
