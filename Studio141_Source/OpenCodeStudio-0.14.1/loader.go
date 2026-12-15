package main

import (
	"archive/zip"
	"bytes"
	"debug/pe"
	"errors"
	"io"
	"strings"
)

const loaderVersion = "1.0.3650.58"

func loaderBytes(pkg []byte) ([]byte, error) {
	z, e := zip.NewReader(bytes.NewReader(pkg), int64(len(pkg)))
	if e != nil {
		return nil, e
	}
	for _, wanted := range []string{"build/native/x64/WebView2Loader.dll", "runtimes/win-x64/native/WebView2Loader.dll"} {
		for _, f := range z.File {
			if !strings.EqualFold(f.Name, wanted) {
				continue
			}
			if f.UncompressedSize64 > 4<<20 {
				return nil, errors.New("DLL size exceeds limit")
			}
			r, e := f.Open()
			if e != nil {
				return nil, e
			}
			b, e := io.ReadAll(io.LimitReader(r, 4<<20))
			r.Close()
			if e != nil {
				return nil, e
			}
			if e = checkLoader(b); e != nil {
				return nil, e
			}
			return b, nil
		}
	}
	return nil, errors.New("Microsoft package does not contain x64 WebView2Loader.dll")
}
func checkLoader(b []byte) error {
	f, e := pe.NewFile(bytes.NewReader(b))
	if e != nil {
		return e
	}
	defer f.Close()
	if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || f.Characteristics&pe.IMAGE_FILE_DLL == 0 {
		return errors.New("WebView2Loader.dll is not a Windows x64 DLL")
	}
	return nil
}
