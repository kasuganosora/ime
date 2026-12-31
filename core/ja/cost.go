package ja

// cost.go holds the value-domain tools used when converting public Japanese
// dictionaries into decoder-ready costs. This file deliberately has no I/O: it
// only defines the arithmetic contract, so the same transform can be reused by
// the offline compiler and by decoder tests.

import (
	"errors"
	"fmt"
	"math"
)

const (
	// v1 dictionary stores a 15-bit word cost.
	MaxStoredWordCost int64 = 0x7FFF
	// v1 connections reserve 30000 for a forbidden transition.
	MaxStoredConnCost int64 = 29999
	InvalidConnCode   int64 = 30000
)

// CostCodec maps a source/profile cost to a stored dictionary integer and back.
// Offsets exist only because some legacy dictionaries (notably NAIST-jdic)
// contain negative costs while v1 storage is unsigned. They must be removed
// before a cost participates in decoding.
type CostCodec struct {
	WordOffset int64 `json:"word_offset"`
	ConnOffset int64 `json:"conn_offset"`
	ConnScale  int64 `json:"conn_scale"`
}

func (c CostCodec) Validate() error {
	if c.ConnScale < 0 {
		return fmt.Errorf("ja: negative connection scale %d", c.ConnScale)
	}
	return nil
}

// QuantizeNegatedFloat32 converts a "larger is better" Float32 score into the
// decoder's "smaller is better" integer cost:
//
//	q = roundToEven(-scale * float64(score))
//
// The score is widened from Float32 to Float64 exactly, as required by the
// azooKey conversion probe. Non-finite scores or scales are rejected.
func QuantizeNegatedFloat32(score float32, scale float64) (int64, error) {
	if math.IsNaN(float64(score)) || math.IsInf(float64(score), 0) {
		return 0, errors.New("ja: non-finite score")
	}
	if math.IsNaN(scale) || math.IsInf(scale, 0) || scale <= 0 {
		return 0, fmt.Errorf("ja: invalid cost scale %v", scale)
	}
	v := -scale * float64(score)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errors.New("ja: quantized cost is not finite")
	}
	r := math.RoundToEven(v)
	// float64 cannot distinguish MaxInt64 from 2^63; reject the upper
	// boundary explicitly and accept MinInt64, which is representable.
	if r < -9223372036854775808.0 || r >= 9223372036854775808.0 {
		return 0, errors.New("ja: quantized cost out of int64 range")
	}
	return int64(r), nil
}

// QuantizeNegatedFloat32Bits is the bit-preserving form used when IR carries a
// raw Float32 value as f32_bits.
func QuantizeNegatedFloat32Bits(bits uint32, scale float64) (int64, error) {
	return QuantizeNegatedFloat32(math.Float32frombits(bits), scale)
}

func addStored(enc int64, offset int64) (int64, bool) {
	return addCost(enc, offset)
}

func subStored(enc int64, offset int64) (int64, bool) {
	if offset > 0 && enc < math.MinInt64+offset {
		return 0, false
	}
	if offset < 0 && enc > math.MaxInt64+offset {
		return 0, false
	}
	return enc - offset, true
}

// EncodeWord applies the storage offset and checks the v1 15-bit range.
func (c CostCodec) EncodeWord(raw int64) (uint32, error) {
	enc, ok := addStored(raw, c.WordOffset)
	if !ok || enc < 0 || enc > MaxStoredWordCost {
		return 0, fmt.Errorf("ja: word cost %d with offset %d is outside v1 range", raw, c.WordOffset)
	}
	return uint32(enc), nil
}

// DecodeWord removes the storage offset. It never clips or saturates.
func (c CostCodec) DecodeWord(enc uint32) (int64, error) {
	if int64(enc) > MaxStoredWordCost {
		return 0, fmt.Errorf("ja: stored word cost %d exceeds v1 range", enc)
	}
	raw, ok := subStored(int64(enc), c.WordOffset)
	if !ok {
		return 0, errors.New("ja: decoded word cost overflows int64")
	}
	return raw, nil
}

// EncodeConn removes the forbidden-transition sentinel question from the
// caller: 30000 is not a cost and cannot be produced by a valid value.
func (c CostCodec) EncodeConn(raw int64) (uint32, error) {
	enc, ok := addStored(raw, c.ConnOffset)
	if !ok || enc < 0 || enc > MaxStoredConnCost {
		return 0, fmt.Errorf("ja: connection cost %d with offset %d is outside valid range", raw, c.ConnOffset)
	}
	return uint32(enc), nil
}

// EncodeInvalidConn returns the storage code for a forbidden transition.
func (c CostCodec) EncodeInvalidConn() uint32 { return uint32(InvalidConnCode) }

// DecodeConn decodes one stored cell. allowed=false means the cell is the
// forbidden-transition sentinel; it must be checked before applying offsets or
// scale and must never be treated as an ordinary numeric cost.
func (c CostCodec) DecodeConn(enc uint32) (raw int64, allowed bool, err error) {
	if int64(enc) == InvalidConnCode {
		return 0, false, nil
	}
	if int64(enc) > InvalidConnCode {
		return 0, false, fmt.Errorf("ja: stored connection code %d exceeds v1 range", enc)
	}
	raw, ok := subStored(int64(enc), c.ConnOffset)
	if !ok {
		return 0, false, errors.New("ja: decoded connection cost overflows int64")
	}
	return raw, true, nil
}

// DecodeConnScaled is DecodeConn followed by the profile's connection scale.
func (c CostCodec) DecodeConnScaled(enc uint32) (cost int64, allowed bool, err error) {
	if err := c.Validate(); err != nil {
		return 0, false, err
	}
	raw, allowed, err := c.DecodeConn(enc)
	if err != nil || !allowed {
		return 0, allowed, err
	}
	scaled, ok := mulCost(raw, c.ConnScale)
	if !ok {
		return 0, false, errors.New("ja: scaled connection cost overflows int64")
	}
	return scaled, true, nil
}
