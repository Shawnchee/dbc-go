//go:build integration

package e2e

import (
	"reflect"
	"testing"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// TestConfigMirrorsMatchGenerated fails if the mirrors drift from the
// generated types. Borsh encodes fields in declaration order.
func TestConfigMirrorsMatchGenerated(t *testing.T) {
	sameFields(t, reflect.TypeFor[dbc.PoolFeeParameters](), reflect.TypeFor[poolFeeParametersWire]())
	sameFields(t, reflect.TypeFor[dbc.ConfigParameters](), reflect.TypeFor[configParametersWire]())
}

// sameFields compares field names and types in order. PoolFees types differ by design.
func sameFields(t *testing.T, gen, mirror reflect.Type) {
	t.Helper()
	if gen.NumField() != mirror.NumField() {
		t.Fatalf("%s has %d fields, mirror has %d", gen.Name(), gen.NumField(), mirror.NumField())
	}
	for i := range gen.NumField() {
		g, m := gen.Field(i), mirror.Field(i)
		if g.Name != m.Name || (g.Name != "PoolFees" && g.Type != m.Type) {
			t.Errorf("%s field %d: generated %s %s, mirror %s %s", gen.Name(), i, g.Name, g.Type, m.Name, m.Type)
		}
	}
}
