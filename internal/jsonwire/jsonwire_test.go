package jsonwire

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

type leaf struct {
	Tags []string `json:"tags"`
}

type inner struct {
	Promoted []int `json:"promoted"`
}

type withEverything struct {
	inner
	List    []leaf            `json:"list"`
	Ptr     *leaf             `json:"ptr"`
	NilPtr  *leaf             `json:"nil_ptr"`
	Any     any               `json:"any"`
	Map     map[string][]int  `json:"map"`
	Array   [2]leaf           `json:"array"`
	Bytes   []byte            `json:"bytes"`
	Raw     json.RawMessage   `json:"raw"`
	Omitted []string          `json:"omitted,omitempty"`
	Skipped []string          `json:"-"`
	When    time.Time         `json:"when"`
	NilMap  map[string]string `json:"nil_map"`
}

func TestMarshalRendersEveryNilSliceAsEmptyArray(t *testing.T) {
	v := withEverything{
		List: []leaf{{}},
		Ptr:  &leaf{},
		Any:  map[string]any{"nested": []leaf(nil), "deeper": []any{leaf{}}},
		Map:  map[string][]int{"k": nil},
		When: time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC),
	}
	got, err := Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"promoted":[],"list":[{"tags":[]}],"ptr":{"tags":[]},"nil_ptr":null,` +
		`"any":{"deeper":[{"tags":[]}],"nested":[]},"map":{"k":[]},` +
		`"array":[{"tags":[]},{"tags":[]}],"bytes":null,"raw":null,` +
		`"when":"2026-11-29T00:00:00Z","nil_map":null}`
	if string(got) != want {
		t.Errorf("Marshal:\n got %s\nwant %s", got, want)
	}
}

func TestTopLevelNilSlice(t *testing.T) {
	got, err := Marshal([]string(nil))
	if err != nil || string(got) != `[]` {
		t.Errorf("Marshal(nil slice) = %s, %v; want []", got, err)
	}
	var buf bytes.Buffer
	if err := Encode(&buf, map[string]any{"items": []int(nil)}); err != nil {
		t.Fatalf("encode: %v", err)
	}
	if buf.String() != "{\"items\":[]}\n" {
		t.Errorf("Encode = %q", buf.String())
	}
}

func TestNormalizeDoesNotMutateTheCaller(t *testing.T) {
	shared := []leaf{{}}
	v := map[string]any{"list": shared}
	if _, err := Marshal(v); err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if shared[0].Tags != nil {
		t.Error("Marshal mutated the caller's slice element")
	}
	if v["list"].([]leaf)[0].Tags != nil {
		t.Error("Marshal mutated the caller's map")
	}
}

func TestNormalizeReturnsTheValueWhenNothingChanges(t *testing.T) {
	v := &leaf{Tags: []string{"a"}}
	if got := Normalize(v); got != any(v) {
		t.Error("Normalize copied a value it had nothing to replace in")
	}
	if Normalize(nil) != nil {
		t.Error("Normalize(nil) != nil")
	}
}

type ownEncoding struct {
	List []string
}

func (ownEncoding) MarshalJSON() ([]byte, error) { return []byte(`"own"`), nil }

func TestTypesThatOwnTheirEncodingAreLeftAlone(t *testing.T) {
	got, err := Marshal(struct {
		O ownEncoding `json:"o"`
	}{})
	if err != nil || string(got) != `{"o":"own"}` {
		t.Errorf("Marshal = %s, %v", got, err)
	}
}

func TestMatchesEncodingJSONWhenThereAreNoNilSlices(t *testing.T) {
	v := withEverything{
		inner: inner{Promoted: []int{1}},
		List:  []leaf{{Tags: []string{"x"}}},
		Array: [2]leaf{{Tags: []string{}}, {Tags: []string{"y"}}},
		Map:   map[string][]int{},
		Bytes: []byte("hi"),
		Raw:   json.RawMessage(`{"a":null}`),
	}
	want, _ := json.Marshal(v)
	got, err := Marshal(v)
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("Marshal diverged from encoding/json:\n got %s\nwant %s", got, want)
	}
}
