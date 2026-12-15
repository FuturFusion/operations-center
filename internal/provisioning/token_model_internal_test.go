package provisioning

import (
	"reflect"
	"strings"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/seed"
	"github.com/stretchr/testify/require"
)

func TestIncusOSUpdateSeed_coversSeedUpdate(t *testing.T) {
	t.Parallel()

	wantKeys := yamlKeys(reflect.TypeFor[seed.Update]())

	gotKeys := yamlKeys(reflect.TypeFor[incusOSUpdateSeed]())

	require.ElementsMatch(t, wantKeys, gotKeys, "incusOSUpdateSeed must have the fields of seed.Update. Add new fields with omitempty, older IncusOS versions reject unknown fields")
}

func yamlKeys(typ reflect.Type) []string {
	var keys []string
	for field := range typ.Fields() {
		name, opts, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if field.Anonymous && opts == "inline" {
			keys = append(keys, yamlKeys(field.Type)...)
			continue
		}

		keys = append(keys, name)
	}

	return keys
}
