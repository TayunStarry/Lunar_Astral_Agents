// Package ggufmeta 读取 GGUF 根元数据中的字符串键值。
// 只扫描元数据段，不加载张量，也不依赖原生库。
package ggufmeta

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
)

const (
	ggufMagic = "GGUF"
	ggufV3    = 3
	maxString = 16 << 20
	maxArray  = 1 << 26
	maxKVs    = 1 << 20
)

// ReadStrings 返回所有以 keyPrefix 开头的根级字符串 KV，键名去掉前缀。
func ReadStrings(path, keyPrefix string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 64<<10)
	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return nil, fmt.Errorf("读取 GGUF 文件头失败: %w", err)
	}
	if string(magic[:]) != ggufMagic {
		return nil, fmt.Errorf("不是 GGUF 文件: %s", path)
	}
	var version uint32
	if err := binary.Read(r, binary.LittleEndian, &version); err != nil {
		return nil, fmt.Errorf("读取 GGUF 版本失败: %w", err)
	}
	if version != ggufV3 {
		return nil, fmt.Errorf("不支持的 GGUF 版本: %d", version)
	}
	var tensorCount, kvCount uint64
	if err := binary.Read(r, binary.LittleEndian, &tensorCount); err != nil {
		return nil, fmt.Errorf("读取 GGUF 张量数量失败: %w", err)
	}
	if err := binary.Read(r, binary.LittleEndian, &kvCount); err != nil {
		return nil, fmt.Errorf("读取 GGUF 元数据数量失败: %w", err)
	}
	_ = tensorCount
	if kvCount > maxKVs {
		return nil, fmt.Errorf("GGUF 元数据数量异常: %d", kvCount)
	}

	out := map[string]string{}
	for i := uint64(0); i < kvCount; i++ {
		key, err := readString(r)
		if err != nil {
			return nil, fmt.Errorf("读取第 %d 个元数据键失败: %w", i, err)
		}
		var typ uint32
		if err := binary.Read(r, binary.LittleEndian, &typ); err != nil {
			return nil, fmt.Errorf("读取元数据 %s 类型失败: %w", key, err)
		}
		if typ == 8 && strings.HasPrefix(key, keyPrefix) {
			val, err := readString(r)
			if err != nil {
				return nil, fmt.Errorf("读取元数据 %s 值失败: %w", key, err)
			}
			out[strings.TrimPrefix(key, keyPrefix)] = val
			continue
		}
		if err := skipValue(r, typ, 0); err != nil {
			return nil, fmt.Errorf("跳过元数据 %s 失败: %w", key, err)
		}
	}
	return out, nil
}

func readString(r io.Reader) (string, error) {
	var n uint64
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return "", err
	}
	if n > maxString {
		return "", fmt.Errorf("字符串长度异常: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func skipString(r io.Reader) error {
	var n uint64
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return err
	}
	if n > maxString {
		return fmt.Errorf("字符串长度异常: %d", n)
	}
	_, err := io.CopyN(io.Discard, r, int64(n))
	return err
}

func valueSize(typ uint32) (uint64, bool) {
	switch typ {
	case 0, 1, 7:
		return 1, true
	case 2, 3:
		return 2, true
	case 4, 5, 6:
		return 4, true
	case 10, 11, 12:
		return 8, true
	default:
		return 0, false
	}
}

func skipValue(r io.Reader, typ uint32, depth int) error {
	if depth > 8 {
		return fmt.Errorf("数组嵌套过深")
	}
	if typ == 8 {
		return skipString(r)
	}
	if size, ok := valueSize(typ); ok {
		_, err := io.CopyN(io.Discard, r, int64(size))
		return err
	}
	if typ != 9 {
		return fmt.Errorf("未知 GGUF 值类型: %d", typ)
	}
	var elem uint32
	if err := binary.Read(r, binary.LittleEndian, &elem); err != nil {
		return err
	}
	var count uint64
	if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
		return err
	}
	if count > maxArray {
		return fmt.Errorf("数组长度异常: %d", count)
	}
	if elem == 9 {
		for i := uint64(0); i < count; i++ {
			if err := skipValue(r, elem, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if elem == 8 {
		for i := uint64(0); i < count; i++ {
			if err := skipString(r); err != nil {
				return err
			}
		}
		return nil
	}
	size, ok := valueSize(elem)
	if !ok {
		return fmt.Errorf("未知 GGUF 数组元素类型: %d", elem)
	}
	if count > 0 && size > math.MaxInt64/count {
		return fmt.Errorf("数组字节数溢出")
	}
	_, err := io.CopyN(io.Discard, r, int64(count*size))
	return err
}