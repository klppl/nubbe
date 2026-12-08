package fish

import (
	"bytes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/blowfish"
)

const fishAlphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
const blockSize = blowfish.BlockSize

func fishEncode(data []byte) string {
	out := make([]byte, 0, len(data)/8*12)
	for len(data) >= 8 {
		for _, half := range []uint32{binary.BigEndian.Uint32(data[4:]), binary.BigEndian.Uint32(data)} {
			for range 6 {
				out = append(out, fishAlphabet[half&63])
				half >>= 6
			}
		}
		data = data[8:]
	}
	return string(out)
}

func fishDecode(text string) []byte {
	if len(text) == 0 || len(text)%12 != 0 {
		return nil
	}
	out := make([]byte, len(text)/12*8)
	for i := 0; i < len(text)/12; i++ {
		for half := range 2 {
			var value uint32
			for j := range 6 {
				digit := strings.IndexByte(fishAlphabet, text[i*12+half*6+j])
				if digit < 0 || (j == 5 && digit > 3) {
					return nil
				}
				value |= uint32(digit) << (6 * j)
			}
			binary.BigEndian.PutUint32(out[i*8+(1-half)*4:], value)
		}
	}
	return out
}

func encrypt(block cipher.Block, mode, text string) string {
	padded := make([]byte, (len(text)/blockSize+1)*blockSize)
	copy(padded, text)
	rand.Read(padded[len(text)+1:])
	if mode == "ecb" {
		for i := 0; i < len(padded); i += blockSize {
			block.Encrypt(padded[i:], padded[i:])
		}
		return "+OK " + fishEncode(padded)
	}
	data := make([]byte, blockSize+len(padded))
	iv := data[:blockSize]
	rand.Read(iv)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(data[blockSize:], padded)
	return "+OK *" + base64.StdEncoding.EncodeToString(data)
}

func payload(text string) (string, bool) {
	for _, prefix := range []string{"+OK ", "mcps "} {
		if body, ok := strings.CutPrefix(text, prefix); ok {
			return body, true
		}
	}
	return "", false
}

func decrypt(block cipher.Block, text string) (string, bool) {
	body, ok := payload(text)
	if !ok {
		return "", false
	}
	body = strings.Join(strings.Fields(body), "")
	var data []byte
	if encoded, cbc := strings.CutPrefix(body, "*"); cbc {
		raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(encoded, "="))
		if err != nil || len(raw) < 2*blockSize || len(raw)%blockSize != 0 {
			return "", false
		}
		data = raw[blockSize:]
		cipher.NewCBCDecrypter(block, raw[:blockSize]).CryptBlocks(data, data)
	} else {
		data = fishDecode(body)
		if data == nil {
			return "", false
		}
		for i := 0; i < len(data); i += blockSize {
			block.Decrypt(data[i:], data[i:])
		}
	}
	if end := bytes.IndexByte(data, 0); end >= 0 {
		data = data[:end]
	}
	if !validPlaintext(data) {
		return "", false
	}
	return string(data), true
}

// validPlaintext rejects undecryptable wrong-key garbage: invalid UTF-8,
// CTCP delimiters (\x01), CR/LF, DEL, and C0 control bytes outside standard
// IRC formatting codes.
func validPlaintext(data []byte) bool {
	if !utf8.Valid(data) {
		return false
	}
	for _, b := range data {
		if b == 0x7f {
			return false
		}
		if b < 0x20 {
			switch b {
			case 0x02, 0x03, 0x04, 0x09, 0x0f, 0x11, 0x16, 0x1d, 0x1e, 0x1f:
			default:
				return false
			}
		}
	}
	return true
}

func encryptedLen(n int, mode string) int {
	blocks := n/blockSize + 1
	if mode == "ecb" {
		return len("+OK ") + blocks*12
	}
	return len("+OK *") + base64.StdEncoding.EncodedLen((blocks+1)*blockSize)
}
