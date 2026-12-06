package client

import (
	"reflect"
	"slices"
	"testing"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// TestConfigWireMatchesGenerated fails if the wire copies drift from the generated types.
// Borsh encodes fields in declaration order.
func TestConfigWireMatchesGenerated(t *testing.T) {
	sameFields(t, reflect.TypeFor[dbc.PoolFeeParameters](), reflect.TypeFor[poolFeeParametersWire]())
	sameFields(t, reflect.TypeFor[dbc.ConfigParameters](), reflect.TypeFor[configParametersWire]())
	sameFields(t, reflect.TypeFor[dbc.CreateConfig2](), reflect.TypeFor[createConfig2Args](), "AccountMetaSlice")
}

// sameFields compares field names and types in order, skipping the named generated
// fields. PoolFees and ConfigParameters differ in type by design.
func sameFields(t *testing.T, gen, wire reflect.Type, skip ...string) {
	t.Helper()
	var g []reflect.StructField
	for i := range gen.NumField() {
		if f := gen.Field(i); !slices.Contains(skip, f.Name) {
			g = append(g, f)
		}
	}
	if len(g) != wire.NumField() {
		t.Fatalf("%s has %d fields, wire copy has %d", gen.Name(), len(g), wire.NumField())
	}
	for i, gf := range g {
		wf := wire.Field(i)
		byDesign := gf.Name == "PoolFees" || gf.Name == "ConfigParameters"
		if gf.Name != wf.Name || (!byDesign && gf.Type != wf.Type) {
			t.Errorf("%s field %d: generated %s %s, wire %s %s", gen.Name(), i, gf.Name, gf.Type, wf.Name, wf.Type)
		}
	}
}

// TestEncodeCreateConfig2OptionBytes checks the Borsh None/Some bytes the generator drops.
func TestEncodeCreateConfig2OptionBytes(t *testing.T) {
	// Discriminator (8) + BaseFeeParameters (8+2+8+8+1).
	const dynamicFeeTag = 8 + 27

	data, err := encodeCreateConfig2(dbc.ConfigParameters{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if data[dynamicFeeTag] != 0 {
		t.Errorf("nil DynamicFee tag = %d, want 0", data[dynamicFeeTag])
	}
	// With an empty curve, the transfer fee option is the last byte.
	if last := data[len(data)-1]; last != 0 {
		t.Errorf("nil TransferFee tag = %d, want 0", last)
	}

	p := dbc.ConfigParameters{PoolFees: dbc.PoolFeeParameters{DynamicFee: &dbc.DynamicFeeParameters{BinStep: 7}}}
	data, err = encodeCreateConfig2(p, &dbc.TransferFeeParameters{TransferFeeBasisPoints: 9})
	if err != nil {
		t.Fatal(err)
	}
	if data[dynamicFeeTag] != 1 || data[dynamicFeeTag+1] != 7 {
		t.Errorf("set DynamicFee = % x, want tag 1 then BinStep 7", data[dynamicFeeTag:dynamicFeeTag+3])
	}
	// TransferFeeParameters is u16 + u8 + u8, after its Some tag.
	if tag := data[len(data)-5]; tag != 1 {
		t.Errorf("set TransferFee tag = %d, want 1", tag)
	}
}

// TestEncodeCreateConfig2TokenSupply checks TokenSupply's tag: Some adds a 1 and 16 bytes where None writes 0.
func TestEncodeCreateConfig2TokenSupply(t *testing.T) {
	none, err := encodeCreateConfig2(dbc.ConfigParameters{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	some, err := encodeCreateConfig2(dbc.ConfigParameters{TokenSupply: &dbc.TokenSupplyParams{PreMigrationTokenSupply: 5}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(some)-len(none) != 16 {
		t.Fatalf("Some adds %d bytes, want 16", len(some)-len(none))
	}
	i := 0
	for none[i] == some[i] {
		i++
	}
	if none[i] != 0 || some[i] != 1 || some[i+1] != 5 {
		t.Errorf("at byte %d: None %d, Some % x; want 0, then 1 and supply 5", i, none[i], some[i:i+3])
	}
}
