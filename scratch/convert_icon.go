package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"os"
)

func main() {
	// 1. Read the JPEG icon
	jpgData, err := os.ReadFile("pkg/tray/icon.jpg")
	if err != nil {
		fmt.Printf("Failed to read icon.jpg: %v\n", err)
		os.Exit(1)
	}

	// 2. Decode the JPEG
	img, _, err := image.Decode(bytes.NewReader(jpgData))
	if err != nil {
		fmt.Printf("Failed to decode JPEG: %v\n", err)
		os.Exit(1)
	}

	// 3. Encode to PNG in memory
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		fmt.Printf("Failed to encode to PNG: %v\n", err)
		os.Exit(1)
	}
	pngBytes := pngBuf.Bytes()

	// 4. Build the ICO header (22 bytes)
	// Reference: https://en.wikipedia.org/wiki/ICO_(file_format)
	header := make([]byte, 22)

	// Reserved: 0 (bytes 0-1)
	// Specifier: 1 for Icon (bytes 2-3)
	binary.LittleEndian.PutUint16(header[2:], 1)
	// Number of images: 1 (bytes 4-5)
	binary.LittleEndian.PutUint16(header[4:], 1)

	// Width: 0 means 256 pixels (byte 6)
	header[6] = 0
	// Height: 0 means 256 pixels (byte 7)
	header[7] = 0
	// Palette color count: 0 for no palette (byte 8)
	header[8] = 0
	// Reserved: 0 (byte 9)
	header[9] = 0
	// Color planes: 1 (bytes 10-11)
	binary.LittleEndian.PutUint16(header[10:], 1)
	// Bits per pixel: 32 (bytes 12-13)
	binary.LittleEndian.PutUint16(header[12:], 32)
	// Image size in bytes (bytes 14-17)
	binary.LittleEndian.PutUint32(header[14:], uint32(len(pngBytes)))
	// Image offset: 22 (bytes 18-21)
	binary.LittleEndian.PutUint32(header[18:], 22)

	// 5. Combine and write to icon.ico
	icoFile, err := os.Create("pkg/tray/icon.ico")
	if err != nil {
		fmt.Printf("Failed to create icon.ico: %v\n", err)
		os.Exit(1)
	}
	defer icoFile.Close()

	if _, err := icoFile.Write(header); err != nil {
		fmt.Printf("Failed to write ICO header: %v\n", err)
		os.Exit(1)
	}
	if _, err := icoFile.Write(pngBytes); err != nil {
		fmt.Printf("Failed to write PNG bytes: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("Successfully converted icon.jpg to pkg/tray/icon.ico!")
}
