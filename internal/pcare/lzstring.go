package pcare

import (
	"errors"
	"strings"
	"unicode/utf16"
)

// Adapted from github.com/daku10/go-lz-string:
//
// # MIT License
//
// # Copyright (c) 2022 daku10
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.
//
// The upstream decoder has no output limit; this version stops before allocating
// more than maxOutput UTF-16 code units.
const (
	uriSafeAlphabet              = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+-$"
	maxDecompressedResponseUnits = 1 << 20
)

var (
	errLZBlank          = errors.New("input should not be blank")
	errLZNotDecodable   = errors.New("input is not decodable")
	errResponseTooLarge = errors.New("decompressed pcare response exceeds limit")
)

type lzReader struct {
	data     string
	val      int
	position int
	index    int
}

func (r *lzReader) next() (int, error) {
	value := 0
	if r.index < len(r.data) {
		if index := strings.IndexByte(uriSafeAlphabet, r.data[r.index]); index > 0 {
			value = index
		}
	}
	r.index++
	return value, nil
}

func decompressFromEncodedURIComponent(compressed string, maxOutput int) (string, error) {
	replaced := strings.ReplaceAll(compressed, " ", "+")
	if replaced == "" {
		return "", errLZBlank
	}
	res, err := lzDecompress(len(replaced), 32, replaced, maxOutput)
	if err != nil {
		return "", err
	}
	return string(utf16.Decode(res)), nil
}

func lzDecompress(length, resetValue int, compressed string, maxOutput int) ([]uint16, error) {
	dictionary := make(map[int][]uint16)
	enlargeIn := 4
	dictSize := 4
	numBits := 3
	var entry []uint16
	result := make([][]uint16, 0)
	var bits, resb, maxpower, power, c int
	var w []uint16

	reader := &lzReader{data: compressed, position: resetValue}
	val, err := reader.next()
	if err != nil {
		return nil, err
	}
	reader.val = val
	reader.index = 1

	for i := 0; i < 3; i++ {
		dictionary[i] = []uint16{uint16(i)}
	}
	bits = 0
	maxpower = 4
	power = 1
	for power != maxpower {
		resb = reader.val & reader.position
		reader.position >>= 1
		if reader.position == 0 {
			reader.position = resetValue
			reader.val, err = reader.next()
			if err != nil {
				return nil, err
			}
		}
		tmp := 0
		if resb > 0 {
			tmp = 1
		}
		bits |= tmp * power
		power <<= 1
	}
	next := bits
	switch next {
	case 0:
		bits = 0
		maxpower = 256
		power = 1
		for power != maxpower {
			resb = reader.val & reader.position
			reader.position >>= 1
			if reader.position == 0 {
				reader.position = resetValue
				reader.val, err = reader.next()
				if err != nil {
					return nil, err
				}
			}
			tmp := 0
			if resb > 0 {
				tmp = 1
			}
			bits |= tmp * power
			power <<= 1
		}
		c = bits
	case 1:
		bits = 0
		maxpower = 65536
		power = 1
		for power != maxpower {
			resb = reader.val & reader.position
			reader.position >>= 1
			if reader.position == 0 {
				reader.position = resetValue
				reader.val, err = reader.next()
				if err != nil {
					return nil, err
				}
			}
			tmp := 0
			if resb > 0 {
				tmp = 1
			}
			bits |= tmp * power
			power <<= 1
		}
		c = bits
	case 2:
		return nil, nil
	}
	dictionary[3] = []uint16{uint16(c)}
	w = []uint16{uint16(c)}
	if maxOutput < 1 {
		return nil, errResponseTooLarge
	}
	result = append(result, []uint16{uint16(c)})
	total := 1

	for {
		if reader.index > length {
			return nil, errLZNotDecodable
		}
		bits = 0
		maxpower = 1 << numBits
		power = 1
		for power != maxpower {
			resb = reader.val & reader.position
			reader.position >>= 1
			if reader.position == 0 {
				reader.position = resetValue
				reader.val, err = reader.next()
				if err != nil {
					return nil, err
				}
			}
			tmp := 0
			if resb > 0 {
				tmp = 1
			}
			bits |= tmp * power
			power <<= 1
		}

		c = bits
		switch c {
		case 0:
			bits = 0
			maxpower = 256
			power = 1
			for power != maxpower {
				resb = reader.val & reader.position
				reader.position >>= 1
				if reader.position == 0 {
					reader.position = resetValue
					reader.val, err = reader.next()
					if err != nil {
						return nil, err
					}
				}
				tmp := 0
				if resb > 0 {
					tmp = 1
				}
				bits |= tmp * power
				power <<= 1
			}

			dictionary[dictSize] = []uint16{uint16(bits)}
			dictSize++
			c = dictSize - 1
			enlargeIn--
		case 1:
			bits = 0
			maxpower = 65536
			power = 1
			for power != maxpower {
				resb = reader.val & reader.position
				reader.position >>= 1
				if reader.position == 0 {
					reader.position = resetValue
					reader.val, err = reader.next()
					if err != nil {
						return nil, err
					}
				}
				tmp := 0
				if resb > 0 {
					tmp = 1
				}
				bits |= tmp * power
				power <<= 1
			}
			dictionary[dictSize] = []uint16{uint16(bits)}
			dictSize++
			c = dictSize - 1
			enlargeIn--
		case 2:
			res := make([]uint16, 0, total)
			for _, r := range result {
				res = append(res, r...)
			}
			return res, nil
		}

		if enlargeIn == 0 {
			enlargeIn = 1 << numBits
			numBits++
		}

		if _, ok := dictionary[c]; ok {
			entry = make([]uint16, len(dictionary[c]))
			copy(entry, dictionary[c])
		} else {
			if c == dictSize {
				entry = make([]uint16, len(w))
				copy(entry, w)
				entry = append(entry, w[0])
			} else {
				return nil, errLZNotDecodable
			}
		}
		if len(entry) > maxOutput-total {
			return nil, errResponseTooLarge
		}
		result = append(result, entry)
		total += len(entry)

		tmp := make([]uint16, len(w))
		copy(tmp, w)
		tmp = append(tmp, entry[0])
		dictionary[dictSize] = tmp
		dictSize++
		enlargeIn--

		w = entry

		if enlargeIn == 0 {
			enlargeIn = 1 << numBits
			numBits++
		}
	}
}
