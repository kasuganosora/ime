package imecore

// mlp.go — IMCM v1 Wide&Deep 重排模型的纯 Go 推理实现（单块无指针布局 + 零临时分配加载）。

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

const (
	MLPInputDim          = 101
	mlpHiddenDim         = 168
	mlpConcatDim         = mlpHiddenDim + MLPInputDim // 269
	imcmMagic            = "IMCM"
	imcmVersion          = 1
	imcmHdrSize          = 24
	imcmFlagRichFeatures = 1 << 0
)

type RerankMLP struct {
	flags uint32
	w0T   [MLPInputDim][mlpHiddenDim]float32
	b0    [mlpHiddenDim]float32
	w1T   [mlpHiddenDim][mlpHiddenDim]float32
	b1    [mlpHiddenDim]float32
	w2H   [mlpHiddenDim]float32
	w2F   [MLPInputDim]float32
}

// Close 是幂等无操作关闭接口（RerankMLP 权重在加载后已转置为单块无指针值结构并立即释放 mmap）。
func (m *RerankMLP) Close() error {
	return nil
}

func (m *RerankMLP) isRichNative() bool {
	return m != nil && (m.flags&imcmFlagRichFeatures) != 0
}

func newRerankMLP(w0, b0, w1, b1, w2 []float32) *RerankMLP {
	m := &RerankMLP{}
	for i := 0; i < mlpHiddenDim; i++ {
		m.b0[i] = b0[i]
		m.b1[i] = b1[i]
		m.w2H[i] = w2[i]
		row0 := w0[i*MLPInputDim : (i+1)*MLPInputDim]
		for j := 0; j < MLPInputDim; j++ {
			m.w0T[j][i] = row0[j]
		}
		row1 := w1[i*mlpHiddenDim : (i+1)*mlpHiddenDim]
		for j := 0; j < mlpHiddenDim; j++ {
			m.w1T[j][i] = row1[j]
		}
	}
	for j := 0; j < MLPInputDim; j++ {
		m.w2F[j] = w2[mlpHiddenDim+j]
	}
	return m
}

func LoadMLP(path string) (*RerankMLP, error) {
	data, mapped, err := mmapReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("mlp: read %s: %w", path, err)
	}
	defer func() { _ = munmapReadOnly(data, mapped) }()
	return ParseMLP(data)
}

// ParseMLP 从内存字节解析 IMCM v1 重排模型（含完整 24 字节头与魔数校验）。
func ParseMLP(data []byte) (*RerankMLP, error) {
	return parseNativeMLP(data)
}

// parseNativeMLP 解析 imecore 原生开源 MLP 模型格式（IMCM v1），直接从字节切片转置填入单块无指针结构，零中间切片分配。
// 布局：Header(24B: "IMCM", ver=1, in=101, h1=168, h2=168, flags=0) + 连续小端 float32 权重 w0,b0,w1,b1,w2。
func parseNativeMLP(data []byte) (*RerankMLP, error) {
	if len(data) < imcmHdrSize || string(data[:4]) != imcmMagic {
		return nil, errors.New("mlp: bad magic (want IMCM)")
	}
	ver := binary.LittleEndian.Uint32(data[4:8])
	inDim := int(binary.LittleEndian.Uint32(data[8:12]))
	h1Dim := int(binary.LittleEndian.Uint32(data[12:16]))
	h2Dim := int(binary.LittleEndian.Uint32(data[16:20]))
	flags := binary.LittleEndian.Uint32(data[20:24])
	if ver != imcmVersion || inDim != MLPInputDim || h1Dim != mlpHiddenDim || h2Dim != mlpHiddenDim {
		return nil, fmt.Errorf("mlp: unsupported IMCM header ver=%d dims=(%d,%d,%d)", ver, inDim, h1Dim, h2Dim)
	}
	totalFloats := mlpHiddenDim*MLPInputDim + mlpHiddenDim + mlpHiddenDim*mlpHiddenDim + mlpHiddenDim + mlpConcatDim
	if imcmHdrSize+totalFloats*4 != len(data) {
		return nil, fmt.Errorf("mlp: IMCM size mismatch %d != %d", len(data), imcmHdrSize+totalFloats*4)
	}

	m := &RerankMLP{flags: flags}
	pos := imcmHdrSize

	// w0: [mlpHiddenDim][MLPInputDim] -> 转置写入 m.w0T[j][i]
	for i := 0; i < mlpHiddenDim; i++ {
		for j := 0; j < MLPInputDim; j++ {
			m.w0T[j][i] = math.Float32frombits(binary.LittleEndian.Uint32(data[pos:]))
			pos += 4
		}
	}
	// b0: [mlpHiddenDim]
	for i := 0; i < mlpHiddenDim; i++ {
		m.b0[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[pos:]))
		pos += 4
	}
	// w1: [mlpHiddenDim][mlpHiddenDim] -> 转置写入 m.w1T[j][i]
	for i := 0; i < mlpHiddenDim; i++ {
		for j := 0; j < mlpHiddenDim; j++ {
			m.w1T[j][i] = math.Float32frombits(binary.LittleEndian.Uint32(data[pos:]))
			pos += 4
		}
	}
	// b1: [mlpHiddenDim]
	for i := 0; i < mlpHiddenDim; i++ {
		m.b1[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[pos:]))
		pos += 4
	}
	// w2: [mlpHiddenDim + MLPInputDim] -> m.w2H + m.w2F
	for i := 0; i < mlpHiddenDim; i++ {
		m.w2H[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[pos:]))
		pos += 4
	}
	for j := 0; j < MLPInputDim; j++ {
		m.w2F[j] = math.Float32frombits(binary.LittleEndian.Uint32(data[pos:]))
		pos += 4
	}
	return m, nil
}

func (m *RerankMLP) Score(features []float32) (float32, error) {
	if m == nil {
		return 0, errors.New("mlp: nil model")
	}
	if len(features) != MLPInputDim {
		return 0, fmt.Errorf("mlp: input dim %d, want %d", len(features), MLPInputDim)
	}
	var fArr [MLPInputDim]float32
	copy(fArr[:], features)
	return m.scoreArray(&fArr), nil
}

// scoreArray 利用输入稀疏性（~65% 零特征）与 ReLU 稀疏性（~55% 零激活）+ 转置权重 8 路展开 SAXPY
// 执行无堆分配的 101→168→168→1 前向推理。
func (m *RerankMLP) scoreArray(features *[MLPInputDim]float32) float32 {
	h1 := m.b0
	var out float32
	for j := 0; j < MLPInputDim; j++ {
		x := features[j]
		if x == 0 {
			continue
		}
		out += m.w2F[j] * x
		col := &m.w0T[j]
		for i := 0; i < mlpHiddenDim; i += 8 {
			h1[i+0] += col[i+0] * x
			h1[i+1] += col[i+1] * x
			h1[i+2] += col[i+2] * x
			h1[i+3] += col[i+3] * x
			h1[i+4] += col[i+4] * x
			h1[i+5] += col[i+5] * x
			h1[i+6] += col[i+6] * x
			h1[i+7] += col[i+7] * x
		}
	}

	h2 := m.b1
	for j := 0; j < mlpHiddenDim; j++ {
		v := h1[j]
		if v <= 0 {
			continue
		}
		col := &m.w1T[j]
		for i := 0; i < mlpHiddenDim; i += 8 {
			h2[i+0] += col[i+0] * v
			h2[i+1] += col[i+1] * v
			h2[i+2] += col[i+2] * v
			h2[i+3] += col[i+3] * v
			h2[i+4] += col[i+4] * v
			h2[i+5] += col[i+5] * v
			h2[i+6] += col[i+6] * v
			h2[i+7] += col[i+7] * v
		}
	}

	for i := 0; i < mlpHiddenDim; i++ {
		if v := h2[i]; v > 0 {
			out += m.w2H[i] * v
		}
	}
	return out
}
