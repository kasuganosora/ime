package ja

import (
	"math"
	"testing"
)

func TestQuantizeNegatedFloat32(t *testing.T) {
	cases := []struct {
		score float32
		scale float64
		want  int64
	}{
		{0, 500, 0},
		{-1, 500, 500},
		{-1.5634, 500, 782},
		{-48.75, 500, 24375},
		{-29.942915, 500, 14971},
		{-0.5, 1, 0}, // ties to even
		{-1.5, 1, 2},
		{-2.5, 1, 2},
		{-3.5, 1, 4},
		{1, 500, -500},
	}
	for _, tc := range cases {
		got, err := QuantizeNegatedFloat32(tc.score, tc.scale)
		if err != nil {
			t.Fatalf("QuantizeNegatedFloat32(%v,%v): %v", tc.score, tc.scale, err)
		}
		if tc.score == -1.5634 || tc.score == -29.942915 {
			want := int64(math.RoundToEven(-tc.scale * float64(tc.score)))
			if got != want {
				t.Fatalf("QuantizeNegatedFloat32(%v,%v) = %d, want exact-probe %d", tc.score, tc.scale, got, want)
			}
		} else if got != tc.want {
			t.Fatalf("QuantizeNegatedFloat32(%v,%v) = %d, want %d", tc.score, tc.scale, got, tc.want)
		}
	}
	// Bit-preserving variant must be identical.
	bits := math.Float32bits(-1.5634)
	got, err := QuantizeNegatedFloat32Bits(bits, 500)
	if err != nil || got != 782 {
		t.Fatalf("QuantizeNegatedFloat32Bits = %d,%v, want 782,nil", got, err)
	}
}

func TestQuantizeNegatedFloat32RejectsInvalidInput(t *testing.T) {
	badScores := []float32{float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))}
	for _, score := range badScores {
		if _, err := QuantizeNegatedFloat32(score, 500); err == nil {
			t.Fatalf("score %v accepted", score)
		}
	}
	for _, scale := range []float64{0, -1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := QuantizeNegatedFloat32(-1, scale); err == nil {
			t.Fatalf("scale %v accepted", scale)
		}
	}
	if _, err := QuantizeNegatedFloat32(-math.MaxFloat32, 1e30); err == nil {
		t.Fatal("overflowing quantized cost accepted")
	}
}

func TestCostCodecNAISTOffsets(t *testing.T) {
	codec := CostCodec{WordOffset: 4381, ConnOffset: 8456, ConnScale: 1}
	if err := codec.Validate(); err != nil {
		t.Fatal(err)
	}
	// Word costs observed in NAIST-jdic range [-4381, 12437].
	for _, raw := range []int64{-4381, -1, 0, 12437} {
		enc, err := codec.EncodeWord(raw)
		if err != nil {
			t.Fatalf("EncodeWord(%d): %v", raw, err)
		}
		back, err := codec.DecodeWord(enc)
		if err != nil || back != raw {
			t.Fatalf("word round trip %d -> %d -> %d,%v", raw, enc, back, err)
		}
	}
	if enc, err := codec.EncodeWord(-4381); err != nil || enc != 0 {
		t.Fatalf("EncodeWord(-4381)=%d,%v, want 0", enc, err)
	}
	if enc, err := codec.EncodeWord(12437); err != nil || enc != 16818 {
		t.Fatalf("EncodeWord(12437)=%d,%v, want 16818", enc, err)
	}
	// Observed matrix probe values; this catches zero-clamping and transposition.
	for _, tc := range []struct {
		raw int64
		enc uint32
	}{
		{-126, 8330},
		{-1052, 7404},
		{-396, 8060},
		{-8456, 0},
		{2959, 11415},
	} {
		enc, err := codec.EncodeConn(tc.raw)
		if err != nil || enc != tc.enc {
			t.Fatalf("EncodeConn(%d)=%d,%v want %d", tc.raw, enc, err, tc.enc)
		}
		raw, allowed, err := codec.DecodeConn(enc)
		if err != nil || !allowed || raw != tc.raw {
			t.Fatalf("DecodeConn(%d)=%d,%v,%v want %d,true", enc, raw, allowed, err, tc.raw)
		}
		scaled, allowed, err := codec.DecodeConnScaled(enc)
		if err != nil || !allowed || scaled != tc.raw {
			t.Fatalf("DecodeConnScaled(%d)=%d,%v,%v", enc, scaled, allowed, err)
		}
	}
}

func TestCostCodecLimitsAndOverflow(t *testing.T) {
	codec := CostCodec{}
	if enc, err := codec.EncodeWord(0); err != nil || enc != 0 {
		t.Fatalf("EncodeWord(0)=%d,%v", enc, err)
	}
	if _, err := codec.EncodeWord(-1); err == nil {
		t.Fatal("negative word cost accepted with zero offset")
	}
	if _, err := codec.EncodeWord(MaxStoredWordCost + 1); err == nil {
		t.Fatal("word cost above v1 range accepted")
	}
	if _, err := codec.DecodeWord(uint32(MaxStoredWordCost + 1)); err == nil {
		t.Fatal("decoded word cost above v1 range accepted")
	}
	// 30000 is the forbidden sentinel, not a legal cost.
	if _, err := codec.EncodeConn(30000); err == nil {
		t.Fatal("30000 encoded as an ordinary connection cost")
	}
	invalid := codec.EncodeInvalidConn()
	if invalid != 30000 {
		t.Fatalf("EncodeInvalidConn=%d", invalid)
	}
	if raw, allowed, err := codec.DecodeConn(invalid); err != nil || allowed || raw != 0 {
		t.Fatalf("DecodeConn(invalid)=%d,%v,%v", raw, allowed, err)
	}
	if _, _, err := codec.DecodeConn(30001); err == nil {
		t.Fatal("unknown connection code accepted")
	}
	// A raw value that would round-trip to 30000 is rejected, too.
	shifted := CostCodec{ConnOffset: 8456}
	if _, err := shifted.EncodeConn(21544); err == nil {
		t.Fatal("encoded value colliding with INVALID accepted")
	}
	// The scale is applied only after validity and offset removal.
	scaled := CostCodec{ConnOffset: 8456, ConnScale: 2}
	raw, allowed, err := scaled.DecodeConnScaled(invalid)
	if err != nil || allowed || raw != 0 {
		t.Fatalf("invalid scaled = %d,%v,%v", raw, allowed, err)
	}
	cost, allowed, err := scaled.DecodeConnScaled(8456 - 126)
	if err != nil || !allowed || cost != -252 {
		t.Fatalf("scaled cell = %d,%v,%v, want -252", cost, allowed, err)
	}
	if err := (CostCodec{ConnScale: -1}).Validate(); err == nil {
		t.Fatal("negative ConnScale validated")
	}
	if _, _, err := (CostCodec{ConnScale: -1}).DecodeConnScaled(0); err == nil {
		t.Fatal("negative ConnScale decoded")
	}
	// Arithmetic overflow must be reported, never wrapped.
	big := CostCodec{WordOffset: math.MaxInt64}
	if _, err := big.EncodeWord(1); err == nil {
		t.Fatal("overflowing encode accepted")
	}
	minOffset := CostCodec{WordOffset: math.MinInt64}
	if _, err := minOffset.DecodeWord(0); err == nil {
		t.Fatal("overflowing decode accepted")
	}
	overScaled := CostCodec{ConnScale: math.MaxInt64}
	if _, _, err := overScaled.DecodeConnScaled(2); err == nil {
		t.Fatal("overflowing scaled decode accepted")
	}
}

func TestCostCodecTableDrivenRoundTrip(t *testing.T) {
	for _, wordOff := range []int64{-10, 0, 10} {
		for _, connOff := range []int64{-5, 0, 5} {
			for _, scale := range []int64{0, 1, 3} {
				codec := CostCodec{WordOffset: wordOff, ConnOffset: connOff, ConnScale: scale}
				for raw := int64(-5); raw <= 20; raw++ {
					if enc, err := codec.EncodeWord(raw); err == nil {
						back, err := codec.DecodeWord(enc)
						if err != nil || back != raw {
							t.Fatalf("codec %+v word %d -> %d -> %d,%v", codec, raw, enc, back, err)
						}
					}
					if enc, err := codec.EncodeConn(raw); err == nil {
						back, allowed, err := codec.DecodeConnScaled(enc)
						if err != nil || !allowed || back != raw*scale {
							t.Fatalf("codec %+v conn %d -> %d -> %d,%v,%v", codec, raw, enc, back, allowed, err)
						}
					}
				}
			}
		}
	}
}
