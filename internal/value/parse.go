package value

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
	"unicode/utf8"

	pb "cloud.google.com/go/firestore/apiv1/firestorepb"
	"google.golang.org/genproto/googleapis/type/latlng"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// parser reads tagged JSON in one pass. Every document a query looks at goes
// through here. Decoding with encoding/json, one json.RawMessage per level,
// scans the same bytes again at each level, and dominated large queries.
type parser struct {
	b    []byte
	i    int
	vecs [][]byte // what {"v": i} refers to
}

func (p *parser) bad(what string) error {
	return fmt.Errorf("value: bad document data at byte %d: want %s", p.i, what)
}

func (p *parser) space() {
	for p.i < len(p.b) {
		switch p.b[p.i] {
		case ' ', '\n', '\t', '\r':
			p.i++
		default:
			return
		}
	}
}

// take consumes c, after any space, if it is next.
func (p *parser) take(c byte) bool {
	p.space()
	if p.i < len(p.b) && p.b[p.i] == c {
		p.i++
		return true
	}
	return false
}

func (p *parser) need(c byte) error {
	if !p.take(c) {
		return p.bad(strconv.QuoteRune(rune(c)))
	}
	return nil
}

func (p *parser) word(w string) bool {
	p.space()
	if len(p.b)-p.i >= len(w) && string(p.b[p.i:p.i+len(w)]) == w {
		p.i += len(w)
		return true
	}
	return false
}

func (p *parser) end() error {
	p.space()
	if p.i != len(p.b) {
		return p.bad("the end")
	}
	return nil
}

func (p *parser) str() (string, error) {
	if err := p.need('"'); err != nil {
		return "", err
	}
	start := p.i
	plain := true // the bytes between the quotes are the string
	for ; p.i < len(p.b); p.i++ {
		switch c := p.b[p.i]; {
		case c == '"':
			raw := p.b[start:p.i]
			p.i++
			if plain && utf8.Valid(raw) {
				return string(raw), nil
			}
			var s string
			if err := json.Unmarshal(p.b[start-1:p.i], &s); err != nil {
				return "", fmt.Errorf("value: bad string: %w", err)
			}
			return s, nil
		case c == '\\':
			plain = false
			p.i++
		case c < 0x20:
			plain = false
		}
	}
	return "", p.bad("the end of a string")
}

// list reads the items of an array or object up to its closing byte.
func (p *parser) list(end byte, item func() error) error {
	if p.take(end) {
		return nil
	}
	for {
		if err := item(); err != nil {
			return err
		}
		if p.take(end) {
			return nil
		}
		if err := p.need(','); err != nil {
			return err
		}
	}
}

func (p *parser) fields() (map[string]*pb.Value, error) {
	if err := p.need('{'); err != nil {
		return nil, err
	}
	out := map[string]*pb.Value{}
	err := p.list('}', func() error {
		k, err := p.str()
		if err != nil {
			return err
		}
		if err := p.need(':'); err != nil {
			return err
		}
		v, err := p.value()
		if err != nil {
			return fmt.Errorf("field %q: %w", k, err)
		}
		out[k] = v
		return nil
	})
	return out, err
}

// value reads one tagged value.
func (p *parser) value() (*pb.Value, error) {
	if err := p.need('{'); err != nil {
		return nil, err
	}
	tag, err := p.str()
	if err != nil {
		return nil, err
	}
	if err := p.need(':'); err != nil {
		return nil, err
	}
	v, err := p.payload(tag)
	if err != nil {
		return nil, err
	}
	return v, p.need('}') // exactly one key
}

func (p *parser) payload(tag string) (*pb.Value, error) {
	switch tag {
	case "z":
		if !p.word("null") {
			return nil, p.bad("null")
		}
		return &pb.Value{ValueType: &pb.Value_NullValue{}}, nil
	case "b":
		if p.word("true") {
			return &pb.Value{ValueType: &pb.Value_BooleanValue{BooleanValue: true}}, nil
		}
		if p.word("false") {
			return &pb.Value{ValueType: &pb.Value_BooleanValue{}}, nil
		}
		return nil, p.bad("a boolean")
	case "m":
		f, err := p.fields()
		if err != nil {
			return nil, err
		}
		return &pb.Value{ValueType: &pb.Value_MapValue{MapValue: &pb.MapValue{Fields: f}}}, nil
	case "a":
		if err := p.need('['); err != nil {
			return nil, err
		}
		values := []*pb.Value{}
		if err := p.list(']', func() error {
			v, err := p.value()
			values = append(values, v)
			return err
		}); err != nil {
			return nil, err
		}
		return &pb.Value{ValueType: &pb.Value_ArrayValue{ArrayValue: &pb.ArrayValue{Values: values}}}, nil
	case "g":
		if err := p.need('['); err != nil {
			return nil, err
		}
		var pair []float64
		if err := p.list(']', func() error {
			s, err := p.str()
			if err != nil {
				return err
			}
			f, err := parseDouble(s)
			pair = append(pair, f)
			return err
		}); err != nil {
			return nil, err
		}
		if len(pair) != 2 {
			return nil, fmt.Errorf("value: geopoint needs [lat,lng], got %d elements", len(pair))
		}
		return &pb.Value{ValueType: &pb.Value_GeoPointValue{
			GeoPointValue: &latlng.LatLng{Latitude: pair[0], Longitude: pair[1]},
		}}, nil
	case "v":
		p.space()
		start := p.i
		for p.i < len(p.b) && p.b[p.i] >= '0' && p.b[p.i] <= '9' {
			p.i++
		}
		n, err := strconv.Atoi(string(p.b[start:p.i]))
		if err != nil {
			return nil, p.bad("a vector's number")
		}
		if n >= len(p.vecs) {
			return nil, fmt.Errorf("value: vector %d is missing, document has %d", n, len(p.vecs))
		}
		return unpackVector(p.vecs[n])
	}
	s, err := p.str() // every other payload is a string
	if err != nil {
		return nil, err
	}
	switch tag {
	case "s":
		return &pb.Value{ValueType: &pb.Value_StringValue{StringValue: s}}, nil
	case "i":
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("value: bad int64 %q: %w", s, err)
		}
		return &pb.Value{ValueType: &pb.Value_IntegerValue{IntegerValue: n}}, nil
	case "d":
		f, err := parseDouble(s)
		if err != nil {
			return nil, err
		}
		return &pb.Value{ValueType: &pb.Value_DoubleValue{DoubleValue: f}}, nil
	case "t":
		ts, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return nil, fmt.Errorf("value: bad timestamp %q: %w", s, err)
		}
		return &pb.Value{ValueType: &pb.Value_TimestampValue{TimestampValue: timestamppb.New(ts)}}, nil
	case "r":
		return &pb.Value{ValueType: &pb.Value_ReferenceValue{ReferenceValue: s}}, nil
	case "s0", "y":
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return nil, fmt.Errorf("value: bad %s payload: %w", tag, err)
		}
		if tag == "s0" {
			return &pb.Value{ValueType: &pb.Value_StringValue{StringValue: string(b)}}, nil
		}
		return &pb.Value{ValueType: &pb.Value_BytesValue{BytesValue: b}}, nil
	}
	return nil, fmt.Errorf("value: unknown tag %q", tag)
}
