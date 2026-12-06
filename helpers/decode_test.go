package helpers

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	bin "github.com/gagliardetto/binary"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// The original decoders predate fields the program added since, which landed in padding.
// These tests decode random account bytes and require that the original struct, written
// back out, reproduces every byte, and that every field with the same name in both structs
// holds the same value.

// randomAccount returns discriminator + random bytes, as long as the generated account.
func randomAccount(t *testing.T, r *rand.Rand, disc []byte, zero any) []byte {
	t.Helper()
	zeroBytes, err := bin.MarshalBorsh(zero)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, len(zeroBytes))
	copy(data, disc)
	for i := len(disc); i < len(data); i++ {
		data[i] = byte(r.Uint32())
	}
	return data
}

// writeBack encodes v as packed little-endian, the layout the original decoders read.
func writeBack(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := binary.Write(&buf, binary.LittleEndian, v); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDeserializePoolConfigMatchesGenerated(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		data := randomAccount(t, r, dbc.PoolConfigDiscriminator, &dbc.PoolConfig{})
		old, err := DeserializePoolConfig(data)
		if err != nil {
			t.Fatal(err)
		}
		if got := writeBack(t, old); !bytes.Equal(got, data[8:]) {
			t.Fatalf("original PoolConfig covers %d of %d bytes or misplaces some", len(got), len(data)-8)
		}
		var gen dbc.PoolConfig
		if err := bin.NewBorshDecoder(data).Decode(&gen); err != nil {
			t.Fatal(err)
		}
		if n := sameNamedFields(t, reflect.ValueOf(*old), reflect.ValueOf(gen), "PoolConfig"); n != poolConfigShared {
			t.Fatalf("compared %d PoolConfig fields, want %d", n, poolConfigShared)
		}
	}
}

func TestDeserializePoolMatchesGenerated(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 200 {
		data := randomAccount(t, r, dbc.VirtualPoolDiscriminator, &dbc.VirtualPool{})
		old, err := DeserializePool(data)
		if err != nil {
			t.Fatal(err)
		}
		if got := writeBack(t, old); !bytes.Equal(got, data[8:]) {
			t.Fatalf("original Pool covers %d of %d bytes or misplaces some", len(got), len(data)-8)
		}
		var gen dbc.VirtualPool
		if err := bin.NewBorshDecoder(data).Decode(&gen); err != nil {
			t.Fatal(err)
		}
		if n := sameNamedFields(t, reflect.ValueOf(*old), reflect.ValueOf(gen.PoolState), "Pool"); n != poolShared {
			t.Fatalf("compared %d Pool fields, want %d", n, poolShared)
		}
	}
}

// Number of leaf fields with the same name in the original and generated structs. A change
// means a struct was edited; recount and check the new field lines up.
const (
	poolConfigShared = 117
	poolShared       = 36
)

// sameNamedFields walks old and gen together, compares every leaf field whose name exists in
// both (skipping padding, which the program has reused), and returns how many it compared.
// Byte arrays such as public keys count as one leaf.
func sameNamedFields(t *testing.T, old, gen reflect.Value, path string) int {
	t.Helper()
	switch {
	case old.Kind() == reflect.Struct && gen.Kind() == reflect.Struct:
		n := 0
		for i := range old.NumField() {
			name := old.Type().Field(i).Name
			g := gen.FieldByName(name)
			if strings.HasPrefix(name, "Padding") || !g.IsValid() {
				continue
			}
			n += sameNamedFields(t, old.Field(i), g, path+"."+name)
		}
		return n
	case old.Kind() == reflect.Array && old.Type().Elem().Kind() != reflect.Uint8:
		if old.Len() != gen.Len() {
			t.Fatalf("%s: length %d, generated %d", path, old.Len(), gen.Len())
		}
		n := 0
		for i := range old.Len() {
			n += sameNamedFields(t, old.Index(i), gen.Index(i), fmt.Sprintf("%s[%d]", path, i))
		}
		return n
	default:
		if fmt.Sprint(old.Interface()) != fmt.Sprint(gen.Interface()) {
			t.Fatalf("%s: original %v, generated %v", path, old.Interface(), gen.Interface())
		}
		return 1
	}
}
