package memory

// storage_bin.go 扁平二进制分区文件（database/bin/<用户名>.bin）。
//
// 文件布局（小端）：
//   - 固定 32 字节头：magic "LMEMBIN"（8B）、版本 u32、正文 CRC32 u32、
//     createdAt i64、记录数 u32、保留 u32；
//   - 正文：顺序编码的记录，每条依次为 id/role/content/url（u32 长度 + UTF-8）、
//     timestamp i64、向量维度 u32、float32 向量。
//
// 记录数、正文 CRC 与尾随字节都会校验；临时文件 + rename 原子替换。

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"strings"

	"LunarSubsystem/LunarHarness/engine/database"
)

const (
	recordsFileExt       = ".bin"
	recordsMagic         = "LMEMBIN1"
	recordsFormatVersion = 1
	recordsHeaderSize    = 32
	maxEmbeddingDim      = 65536
)

func partitionFilePath(localDir, name string) string {
	return database.PathFor(localDir, name+recordsFileExt)
}

func hasPartitionFile(localDir, name string) bool {
	info, err := os.Stat(partitionFilePath(localDir, name))
	return err == nil && !info.IsDir()
}

func encodePartition(createdAt int64, records []Record) []byte {
	body := make([]byte, 0, 64+len(records)*64)
	for _, rec := range records {
		body = appendBinString(body, rec.ID)
		body = appendBinString(body, rec.Role)
		body = appendBinString(body, rec.Content)
		body = appendBinString(body, rec.URL)
		var buf [8]byte
		binary.LittleEndian.PutUint64(buf[:], uint64(rec.Timestamp))
		body = append(body, buf[:]...)
		var dim [4]byte
		binary.LittleEndian.PutUint32(dim[:], uint32(len(rec.Embedding)))
		body = append(body, dim[:]...)
		for _, v := range rec.Embedding {
			binary.LittleEndian.PutUint32(dim[:], math.Float32bits(v))
			body = append(body, dim[:]...)
		}
	}
	out := make([]byte, recordsHeaderSize+len(body))
	copy(out[0:8], []byte(recordsMagic))
	binary.LittleEndian.PutUint32(out[8:12], recordsFormatVersion)
	binary.LittleEndian.PutUint32(out[12:16], crc32.ChecksumIEEE(body))
	binary.LittleEndian.PutUint64(out[16:24], uint64(createdAt))
	binary.LittleEndian.PutUint32(out[24:28], uint32(len(records)))
	binary.LittleEndian.PutUint32(out[28:32], 0)
	copy(out[recordsHeaderSize:], body)
	return out
}

func appendBinString(dst []byte, s string) []byte {
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(s)))
	dst = append(dst, lenBuf[:]...)
	return append(dst, s...)
}

func decodePartition(raw []byte) (int64, []Record, error) {
	if len(raw) < recordsHeaderSize {
		return 0, nil, errors.New("分区文件过短")
	}
	if string(raw[0:8]) != recordsMagic {
		return 0, nil, errors.New("分区文件 magic 不符")
	}
	if version := binary.LittleEndian.Uint32(raw[8:12]); version != recordsFormatVersion {
		return 0, nil, fmt.Errorf("分区文件版本不支持: %d", version)
	}
	createdAt := int64(binary.LittleEndian.Uint64(raw[16:24]))
	count := int(binary.LittleEndian.Uint32(raw[24:28]))
	body := raw[recordsHeaderSize:]
	if got, want := crc32.ChecksumIEEE(body), binary.LittleEndian.Uint32(raw[12:16]); got != want {
		return 0, nil, fmt.Errorf("分区文件校验失败: crc=%08x want=%08x", got, want)
	}
	offset := 0
	readString := func() (string, error) {
		if offset+4 > len(body) {
			return "", errors.New("字符串长度越界")
		}
		n := int(binary.LittleEndian.Uint32(body[offset : offset+4]))
		offset += 4
		if n < 0 || offset+n > len(body) {
			return "", errors.New("字符串内容越界")
		}
		s := string(body[offset : offset+n])
		offset += n
		return s, nil
	}
	records := make([]Record, 0, count)
	for i := 0; i < count; i++ {
		rec := Record{}
		var err error
		if rec.ID, err = readString(); err != nil {
			return 0, nil, fmt.Errorf("记录 %d id: %w", i, err)
		}
		if rec.Role, err = readString(); err != nil {
			return 0, nil, fmt.Errorf("记录 %d role: %w", i, err)
		}
		if rec.Content, err = readString(); err != nil {
			return 0, nil, fmt.Errorf("记录 %d content: %w", i, err)
		}
		if rec.URL, err = readString(); err != nil {
			return 0, nil, fmt.Errorf("记录 %d url: %w", i, err)
		}
		if offset+8 > len(body) {
			return 0, nil, fmt.Errorf("记录 %d timestamp 越界", i)
		}
		rec.Timestamp = int64(binary.LittleEndian.Uint64(body[offset : offset+8]))
		offset += 8
		if offset+4 > len(body) {
			return 0, nil, fmt.Errorf("记录 %d 向量长度越界", i)
		}
		dim := int(binary.LittleEndian.Uint32(body[offset : offset+4]))
		offset += 4
		if dim < 0 || dim > maxEmbeddingDim || offset+dim*4 > len(body) {
			return 0, nil, fmt.Errorf("记录 %d 向量维度非法: %d", i, dim)
		}
		if dim > 0 {
			rec.Embedding = make([]float32, dim)
			for j := 0; j < dim; j++ {
				rec.Embedding[j] = math.Float32frombits(binary.LittleEndian.Uint32(body[offset : offset+4]))
				offset += 4
			}
		}
		records = append(records, rec)
	}
	if offset != len(body) {
		return 0, nil, fmt.Errorf("分区文件尾部有多余字节: %d", len(body)-offset)
	}
	return createdAt, records, nil
}

func writePartitionFile(path string, createdAt int64, records []Record) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("分区路径为空")
	}
	raw := encodePartition(createdAt, records)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func readPartitionFile(path string) (int64, []Record, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, nil, err
	}
	return decodePartition(raw)
}
