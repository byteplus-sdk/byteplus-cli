package cmd

import (
	"strings"
	"testing"

	"github.com/byteplus-sdk/byteplus-cli/asset"
	"github.com/byteplus-sdk/byteplus-cli/structset"
	"github.com/byteplus-sdk/byteplus-cli/typeset"
)

// Every structure service version must ship matching metadata and types;
// otherwise NewRootSupport silently drops the package (volcengine-cli CR-009).
func TestStructureAssetsHaveMetadataAndTypes(t *testing.T) {
	metadata := map[string]bool{}
	for _, name := range asset.AssetNames() {
		metadata[name] = true
	}
	types := map[string]bool{}
	for _, name := range typeset.AssetNames() {
		types[name] = true
	}
	for _, name := range structset.AssetNames() {
		spaces := strings.Split(name, "/")
		if len(spaces) != 5 {
			continue
		}
		dir := spaces[2] + "/" + spaces[3]
		if want := spaces[0] + "/metadata/" + dir + "/metadata.json"; !metadata[want] {
			t.Errorf("%s has no metadata asset %s", name, want)
		}
		if want := spaces[0] + "/metatype/" + dir + "/meta_type.json"; !types[want] {
			t.Errorf("%s has no type asset %s", name, want)
		}
	}
}
