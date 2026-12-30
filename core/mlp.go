package imecore

// mlp.go — IMCM v1 Wide&Deep 重排模型的纯 Go 推理实现（按需零拷贝延迟转置 + 单块无指针布局）。

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"unsafe"
)

const (
	MLPInputDim          = 101
	mlpHiddenDim         = 168
	mlpConcatDim         = mlpHiddenDim + MLPInputDim // 269
	imcmMagic            = "IMCM"
	imcmVersion          = 1
	imcmHdrSize          = 24
	imcmFlagRichFeatures = 1 << 0
	imcmTotalFloats      = mlpHiddenDim*MLPInputDim + mlpHiddenDim + mlpHiddenDim*mlpHiddenDim + mlpHiddenDim + mlpConcatDim
	imcmTotalBytes       = imcmHdrSize + imcmTotalFloats*4
)

var mlpHostLittleEndian = func() bool {
	var x uint16 = 1
	return *(*byte)(unsafe.Pointer(&x)) == 1
}()

type mlpWeights struct {
	w0T [MLPInputDim][mlpHiddenDim]float32
	b0  [mlpHiddenDim]float32
	w1T [mlpHiddenDim][mlpHiddenDim]float32
	b1  [mlpHiddenDim]float32
	w2H [mlpHiddenDim]float32
	w2F [MLPInputDim]float32
}

type RerankMLP struct {
	flags    uint32
	weights  atomic.Pointer[mlpWeights]
	mu       sync.Mutex
	mmapData []byte
	mapped   bool
}

// Close 释放尚未完成首次转置的只读 mmap 映射（幂等安全；已转置或内存解析实例为空操作）。
func (m *RerankMLP) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	data := m.mmapData
	mapped := m.mapped
	m.mmapData = nil
	m.mapped = false
	m.mu.Unlock()
	return munmapReadOnly(data, mapped)
}

func (m *RerankMLP) isRichNative() bool {
	return m != nil && (m.flags&imcmFlagRichFeatures) != 0
}

func newRerankMLP(w0, b0, w1, b1, w2 []float32) *RerankMLP {
	w := &mlpWeights{}
	for i := 0; i < mlpHiddenDim; i++ {
		w.b0[i] = b0[i]
		w.b1[i] = b1[i]
		w.w2H[i] = w2[i]
		row0 := w0[i*MLPInputDim : (i+1)*MLPInputDim]
		for j := 0; j < MLPInputDim; j++ {
			w.w0T[j][i] = row0[j]
		}
		row1 := w1[i*mlpHiddenDim : (i+1)*mlpHiddenDim]
		for j := 0; j < mlpHiddenDim; j++ {
			w.w1T[j][i] = row1[j]
		}
	}
	for j := 0; j < MLPInputDim; j++ {
		w.w2F[j] = w2[mlpHiddenDim+j]
	}
	m := &RerankMLP{}
	m.weights.Store(w)
	return m
}

func validateIMCMHeader(data []byte) (uint32, error) {
	if len(data) < imcmHdrSize || string(data[:4]) != imcmMagic {
		return 0, errors.New("mlp: bad magic (want IMCM)")
	}
	ver := binary.LittleEndian.Uint32(data[4:8])
	inDim := int(binary.LittleEndian.Uint32(data[8:12]))
	h1Dim := int(binary.LittleEndian.Uint32(data[12:16]))
	h2Dim := int(binary.LittleEndian.Uint32(data[16:20]))
	flags := binary.LittleEndian.Uint32(data[20:24])
	if ver != imcmVersion || inDim != MLPInputDim || h1Dim != mlpHiddenDim || h2Dim != mlpHiddenDim {
		return 0, fmt.Errorf("mlp: unsupported IMCM header ver=%d dims=(%d,%d,%d)", ver, inDim, h1Dim, h2Dim)
	}
	if len(data) != imcmTotalBytes {
		return 0, fmt.Errorf("mlp: IMCM size mismatch %d != %d", len(data), imcmTotalBytes)
	}
	return flags, nil
}

// LoadMLP 通过只读零拷贝 mmap 校验头部并延迟到首次推理时分块转置权重（转置完成后立即解映射），
// 使 LoadDataDir 启动阶段仅触碰 24B 文件头、堆增量接近 0 B。
func LoadMLP(path string) (*RerankMLP, error) {
	data, mapped, err := mmapReadOnly(path)
	if err != nil {
		return nil, fmt.Errorf("mlp: read %s: %w", path, err)
	}
	flags, err := validateIMCMHeader(data)
	if err != nil {
		_ = munmapReadOnly(data, mapped)
		return nil, err
	}
	if !mapped {
		w := decodeMLPWeights(data[imcmHdrSize:])
		m := &RerankMLP{flags: flags}
		m.weights.Store(w)
		return m, nil
	}
	return &RerankMLP{
		flags:    flags,
		mmapData: data,
		mapped:   true,
	}, nil
}

// ParseMLP 从内存字节解析 IMCM v1 重排模型（含完整 24 字节头与魔数校验）。
func ParseMLP(data []byte) (*RerankMLP, error) {
	flags, err := validateIMCMHeader(data)
	if err != nil {
		return nil, err
	}
	w := decodeMLPWeights(data[imcmHdrSize:])
	m := &RerankMLP{flags: flags}
	m.weights.Store(w)
	return m, nil
}

// decodeMLPWeights 将 IMCM 连续小端 float32 载荷以 8x8 分块转置填入单块无指针 mlpWeights。
func decodeMLPWeights(payload []byte) *mlpWeights {
	w := &mlpWeights{}
	if mlpHostLittleEndian && len(payload) >= imcmTotalFloats*4 && uintptr(unsafe.Pointer(&payload[0]))&3 == 0 {
		src := unsafe.Slice((*float32)(unsafe.Pointer(&payload[0])), imcmTotalFloats)
		const tile = 8

		// w0: [168][101] -> w0T[101][168] (168 = 21 * 8)
		w0Src := src[:mlpHiddenDim*MLPInputDim]
		for i0 := 0; i0 < mlpHiddenDim; i0 += tile {
			j0 := 0
			for ; j0+tile <= MLPInputDim; j0 += tile {
				for di := 0; di < tile; di++ {
					row := w0Src[(i0+di)*MLPInputDim+j0:]
					_ = row[7]
					i := i0 + di
					w.w0T[j0+0][i] = row[0]
					w.w0T[j0+1][i] = row[1]
					w.w0T[j0+2][i] = row[2]
					w.w0T[j0+3][i] = row[3]
					w.w0T[j0+4][i] = row[4]
					w.w0T[j0+5][i] = row[5]
					w.w0T[j0+6][i] = row[6]
					w.w0T[j0+7][i] = row[7]
				}
			}
			for di := 0; di < tile; di++ {
				row := w0Src[(i0+di)*MLPInputDim+j0:]
				i := i0 + di
				for j := j0; j < MLPInputDim; j++ {
					w.w0T[j][i] = row[j-j0]
				}
			}
		}

		pos := mlpHiddenDim * MLPInputDim
		copy(w.b0[:], src[pos:pos+mlpHiddenDim])
		pos += mlpHiddenDim

		// w1: [168][168] -> w1T[168][168]
		w1Src := src[pos : pos+mlpHiddenDim*mlpHiddenDim]
		for i0 := 0; i0 < mlpHiddenDim; i0 += tile {
			for j0 := 0; j0 < mlpHiddenDim; j0 += tile {
				for di := 0; di < tile; di++ {
					row := w1Src[(i0+di)*mlpHiddenDim+j0:]
					_ = row[7]
					i := i0 + di
					w.w1T[j0+0][i] = row[0]
					w.w1T[j0+1][i] = row[1]
					w.w1T[j0+2][i] = row[2]
					w.w1T[j0+3][i] = row[3]
					w.w1T[j0+4][i] = row[4]
					w.w1T[j0+5][i] = row[5]
					w.w1T[j0+6][i] = row[6]
					w.w1T[j0+7][i] = row[7]
				}
			}
		}

		pos += mlpHiddenDim * mlpHiddenDim
		copy(w.b1[:], src[pos:pos+mlpHiddenDim])
		pos += mlpHiddenDim
		copy(w.w2H[:], src[pos:pos+mlpHiddenDim])
		pos += mlpHiddenDim
		copy(w.w2F[:], src[pos:pos+MLPInputDim])
		return w
	}

	// 非对齐切片或大端架构安全回退路径
	pos := 0
	for i := 0; i < mlpHiddenDim; i++ {
		for j := 0; j < MLPInputDim; j++ {
			w.w0T[j][i] = math.Float32frombits(binary.LittleEndian.Uint32(payload[pos:]))
			pos += 4
		}
	}
	for i := 0; i < mlpHiddenDim; i++ {
		w.b0[i] = math.Float32frombits(binary.LittleEndian.Uint32(payload[pos:]))
		pos += 4
	}
	for i := 0; i < mlpHiddenDim; i++ {
		for j := 0; j < mlpHiddenDim; j++ {
			w.w1T[j][i] = math.Float32frombits(binary.LittleEndian.Uint32(payload[pos:]))
			pos += 4
		}
	}
	for i := 0; i < mlpHiddenDim; i++ {
		w.b1[i] = math.Float32frombits(binary.LittleEndian.Uint32(payload[pos:]))
		pos += 4
	}
	for i := 0; i < mlpHiddenDim; i++ {
		w.w2H[i] = math.Float32frombits(binary.LittleEndian.Uint32(payload[pos:]))
		pos += 4
	}
	for j := 0; j < MLPInputDim; j++ {
		w.w2F[j] = math.Float32frombits(binary.LittleEndian.Uint32(payload[pos:]))
		pos += 4
	}
	return w
}

func (m *RerankMLP) loadWeights() *mlpWeights {
	if w := m.weights.Load(); w != nil {
		return w
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if w := m.weights.Load(); w != nil {
		return w
	}
	if len(m.mmapData) < imcmTotalBytes {
		return nil
	}
	w := decodeMLPWeights(m.mmapData[imcmHdrSize:])
	m.weights.Store(w)
	data, mapped := m.mmapData, m.mapped
	m.mmapData = nil
	m.mapped = false
	_ = munmapReadOnly(data, mapped)
	return w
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
	w := m.loadWeights()
	if w == nil {
		return 0
	}
	h1 := w.b0
	var out float32
	for j := 0; j < MLPInputDim; j++ {
		x := features[j]
		if x == 0 {
			continue
		}
		out += w.w2F[j] * x
		col := &w.w0T[j]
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

	h2 := w.b1
	for j := 0; j < mlpHiddenDim; j++ {
		v := h1[j]
		if v <= 0 {
			continue
		}
		col := &w.w1T[j]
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
			out += w.w2H[i] * v
		}
	}
	return out
}
