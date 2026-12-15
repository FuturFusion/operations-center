package provisioning

import (
	"encoding"
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/seed"
	"github.com/stretchr/testify/require"
)

var updateGolden = flag.Bool("update-golden", false, "update the golden files in testdata")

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

func TestIncusOSSeedKeys(t *testing.T) {
	t.Parallel()

	const goldenFile = "testdata/incusos_seed_keys.golden"

	seedTypes := map[string]reflect.Type{
		"provider": reflect.TypeFor[seed.Provider](),
	}

	for field := range reflect.TypeFor[TokenImageSeedConfigs]().Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		seedTypes[name] = field.Type
	}

	seedTypes["update"] = reflect.TypeFor[incusOSUpdateSeed]()

	keys := make([]string, 0, len(seedTypes))
	for name, typ := range seedTypes {
		keys = append(keys, requiredYAMLKeys(name, typ, map[reflect.Type]bool{})...)
	}

	slices.Sort(keys)
	got := strings.Join(keys, "\n") + "\n"

	if *updateGolden {
		err := os.WriteFile(goldenFile, []byte(got), 0o600)
		require.NoError(t, err)
	}

	want, err := os.ReadFile(goldenFile)
	require.NoError(t, err)

	require.Equal(t, string(want), got, "Seed keys without omitempty changed. Older IncusOS versions reject seeds with unknown fields. Check the new keys, then run the test with -update-golden")
}

type yamlMarshaler interface {
	MarshalYAML() (any, error)
}

func requiredYAMLKeys(prefix string, typ reflect.Type, visiting map[reflect.Type]bool) []string {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array || typ.Kind() == reflect.Map {
		typ = typ.Elem()
	}

	if typ.Kind() != reflect.Struct || visiting[typ] || hasCustomMarshaler(typ) {
		return nil
	}

	visiting[typ] = true
	defer delete(visiting, typ)

	var keys []string
	for field := range typ.Fields() {
		if !field.IsExported() {
			continue
		}

		tag := field.Tag.Get("yaml")
		name, opts, _ := strings.Cut(tag, ",")
		if name == "-" {
			continue
		}

		if field.Anonymous && strings.Contains(opts, "inline") {
			keys = append(keys, requiredYAMLKeys(prefix, field.Type, visiting)...)
			continue
		}

		if name == "" {
			name = strings.ToLower(field.Name)
		}

		key := prefix + "." + name
		if !strings.Contains(opts, "omitempty") {
			keys = append(keys, key)
		}

		keys = append(keys, requiredYAMLKeys(key, field.Type, visiting)...)
	}

	return keys
}

func hasCustomMarshaler(typ reflect.Type) bool {
	ptr := reflect.PointerTo(typ)
	for _, iface := range []reflect.Type{
		reflect.TypeFor[yamlMarshaler](),
		reflect.TypeFor[json.Marshaler](),
		reflect.TypeFor[encoding.TextMarshaler](),
	} {
		if typ.Implements(iface) || ptr.Implements(iface) {
			return true
		}
	}

	return false
}
