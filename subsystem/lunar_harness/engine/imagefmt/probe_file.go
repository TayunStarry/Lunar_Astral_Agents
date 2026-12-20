package imagefmt

// probe_file.go 文件级 APNG/WebP 动图扫描与 JPEG 头尺寸解析。

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// IsAnimatedPNGFile 按文件块扫描判定 PNG 文件是否为 APNG（不整读文件）。
func IsAnimatedPNGFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return false
	}
	fileSize := stat.Size()
	sig := make([]byte, len(pngSignature))
	if _, err := io.ReadFull(f, sig); err != nil || !bytes.Equal(sig, pngSignature) {
		return false
	}
	offset := int64(len(pngSignature))
	header := make([]byte, 8)
	for i := 0; i < maxProbeChunks && offset+8 <= fileSize; i++ {
		if _, err := f.ReadAt(header, offset); err != nil {
			return false
		}
		length := int64(binary.BigEndian.Uint32(header[0:4]))
		switch string(header[4:8]) {
		case "acTL":
			return true
		case "IDAT", "IEND":
			return false
		}
		if offset+12+length > fileSize {
			return false
		}
		offset += 12 + length
	}
	return false
}

// IsAnimatedWebPFile 按文件块扫描判定 WebP 文件是否为动态 WebP（不整读文件）。
func IsAnimatedWebPFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return false
	}
	fileSize := uint64(stat.Size())
	if fileSize < 12 {
		return false
	}
	head := make([]byte, 12)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	if string(head[0:4]) != "RIFF" || string(head[8:12]) != "WEBP" {
		return false
	}
	fileEnd := 8 + uint64(binary.LittleEndian.Uint32(head[4:8]))
	if fileEnd > fileSize {
		fileEnd = fileSize
	}
	offset := uint64(12)
	chunkHeader := make([]byte, 8)
	for i := 0; i < maxProbeChunks && offset+8 <= fileEnd; i++ {
		if _, err := f.ReadAt(chunkHeader, int64(offset)); err != nil {
			return false
		}
		chunkType := string(chunkHeader[0:4])
		chunkSize := uint64(binary.LittleEndian.Uint32(chunkHeader[4:8]))
		if chunkType == "ANIM" {
			return true
		}
		if offset+8+chunkSize > fileEnd {
			return false
		}
		offset += 8 + chunkSize
		if chunkSize%2 == 1 {
			offset++
		}
	}
	return false
}

// webPDimensions 解析 WebP 容器尺寸（覆盖 VP8 / VP8L / VP8X 三种块）
func webPDimensions(path string) (int, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	// 跳过 RIFF(4) + 长度(4) + WEBP(4) + 块标识(4) + 块长度(4) = 20 字节
	head := make([]byte, 20+10)
	if _, err := io.ReadFull(f, head); err != nil {
		return 0, 0, fmt.Errorf("WebP 头读取不足: %v", err)
	}
	format := string(head[12:16])
	chunk := head[20:]
	switch format {
	case "VP8 ":
		if len(chunk) >= 10 {
			w := int(binary.LittleEndian.Uint16(chunk[6:8]) & 0x3FFF)
			h := int(binary.LittleEndian.Uint16(chunk[8:10]) & 0x3FFF)
			return w, h, nil
		}
	case "VP8L":
		if len(chunk) >= 5 {
			bits := binary.LittleEndian.Uint32(chunk[1:5])
			w := int(bits&0x3FFF) + 1
			h := int((bits>>14)&0x3FFF) + 1
			return w, h, nil
		}
	case "VP8X":
		if len(chunk) >= 10 {
			w := int(uint32(chunk[4])|uint32(chunk[5])<<8|uint32(chunk[6])<<16) + 1
			h := int(uint32(chunk[7])|uint32(chunk[8])<<8|uint32(chunk[9])<<16) + 1
			return w, h, nil
		}
	}
	return 0, 0, fmt.Errorf("无法解析 WebP 尺寸")
}

// jpegDimensions 顺序扫描 JPEG 段，定位 SOFn 帧头读取宽高
func jpegDimensions(r io.Reader) (int, int, error) {
	reader := bufio.NewReader(r)
	// 跳过 SOI
	if _, err := reader.Discard(2); err != nil {
		return 0, 0, err
	}
	for {
		marker, err := readJPEGMarker(reader)
		if err != nil {
			return 0, 0, err
		}
		// 无载荷的标记（RSTn / TEM）继续扫描
		if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		lengthBytes := make([]byte, 2)
		if _, err := io.ReadFull(reader, lengthBytes); err != nil {
			return 0, 0, err
		}
		length := int(binary.BigEndian.Uint16(lengthBytes))
		if length < 2 {
			return 0, 0, fmt.Errorf("JPEG 段长度非法")
		}
		// SOF0..SOF15（0xC0..0xCF，排除 DHT 0xC4 / JPG 0xC8 / DAC 0xCC）
		if marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 && marker != 0xCC {
			payload := make([]byte, length-2)
			if _, err := io.ReadFull(reader, payload); err != nil {
				return 0, 0, err
			}
			if len(payload) < 5 {
				return 0, 0, fmt.Errorf("JPEG SOF 段过短")
			}
			h := int(binary.BigEndian.Uint16(payload[1:3]))
			w := int(binary.BigEndian.Uint16(payload[3:5]))
			return w, h, nil
		}
		if _, err := reader.Discard(length - 2); err != nil {
			return 0, 0, err
		}
	}
}

// readJPEGMarker 读取下一个 JPEG 标记（跳过 0xFF 填充字节）
func readJPEGMarker(r *bufio.Reader) (byte, error) {
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		if b != 0xFF {
			continue
		}
		// 标准允许多个 0xFF 填充，取首个非 0xFF 字节作为标记码
		for {
			next, err := r.ReadByte()
			if err != nil {
				return 0, err
			}
			if next == 0xFF {
				continue
			}
			return next, nil
		}
	}
}
