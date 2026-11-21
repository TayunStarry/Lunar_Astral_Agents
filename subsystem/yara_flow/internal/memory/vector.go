package memory

import (
	"sync"

	"github.com/fogfish/hnsw"
	fvector "github.com/fogfish/hnsw/vector"
	surface "github.com/kshard/vector"
)

// vectorIndex 记忆条目的 HNSW 索引：只服务语义召回，不参与事实判定。
// 事实与情景各持一个实例，内部 key 为 uint32（HNSW 要求），对外仍是 mem_* 的 int64 主键。
type vectorIndex struct {
	mu      sync.RWMutex
	index   *hnsw.HNSW[fvector.VF32]
	keyToID map[uint32]int64
	idToKey map[int64]uint32
	nextKey uint32
	dim     int
}

func newVectorIndex(dim int) *vectorIndex {
	if dim <= 0 {
		dim = 1024
	}
	v := &vectorIndex{
		keyToID: make(map[uint32]int64),
		idToKey: make(map[int64]uint32),
		nextKey: 1,
		dim:     dim,
	}
	v.index = newHNSW()
	return v
}

func newHNSW() *hnsw.HNSW[fvector.VF32] {
	return hnsw.New[fvector.VF32](
		fvector.SurfaceVF32(surface.Cosine()),
		hnsw.WithM(16),
		hnsw.WithEfConstruction(200),
		hnsw.WithM0(32),
	)
}

// insert 插入/更新一条向量（同一 id 复用 key，HNSW 按 key 覆盖）。
func (v *vectorIndex) insert(id int64, vec []float32) {
	if v == nil || v.index == nil || id <= 0 || len(vec) != v.dim {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	key, ok := v.idToKey[id]
	if !ok {
		key = v.nextKey
		v.nextKey++
	}
	v.keyToID[key] = id
	v.idToKey[id] = key
	v.index.Insert(fvector.VF32{Key: key, Vec: vec})
}

// search 返回与 query 最相近的 topK 个记录 id。
func (v *vectorIndex) search(query []float32, topK, efSearch int) []int64 {
	if v == nil || v.index == nil || len(query) != v.dim {
		return nil
	}
	if topK <= 0 {
		topK = 8
	}
	if efSearch <= 0 {
		efSearch = 50
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	// HNSW 在 topK/efSearch 大于索引规模时会越界（空索引尤其明显），先夹紧。
	n := v.index.Size()
	if n == 0 {
		return nil
	}
	if topK > n {
		topK = n
	}
	if efSearch < topK {
		efSearch = topK
	}
	hits := v.index.Search(fvector.VF32{Vec: query}, topK, efSearch)
	out := make([]int64, 0, len(hits))
	for _, hit := range hits {
		if id, ok := v.keyToID[hit.Key]; ok {
			out = append(out, id)
		}
	}
	return out
}

func (v *vectorIndex) size() int {
	if v == nil || v.index == nil {
		return 0
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.index.Size()
}

// replace 用全量条目重建索引（启动重建/批量收敛），与 insert/search 并发安全。
func (v *vectorIndex) replace(entries map[int64][]float32) {
	if v == nil {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.index = newHNSW()
	v.keyToID = make(map[uint32]int64, len(entries))
	v.idToKey = make(map[int64]uint32, len(entries))
	v.nextKey = 1
	for id, vec := range entries {
		if id <= 0 || len(vec) != v.dim {
			continue
		}
		key := v.nextKey
		v.nextKey++
		v.keyToID[key] = id
		v.idToKey[id] = key
		v.index.Insert(fvector.VF32{Key: key, Vec: vec})
	}
}
