package selection

import (
	"crypto/sha512"
	"math/big"
)

// pyRandom is a faithful port of CPython's random.Random for the two seeding
// forms the original uses: an int seed (assign_ids) and a str seed (stream
// order). Go's math/rand produces a different sequence, which would change the
// anonymous-id mapping and the seeded task order, so the port carries its own
// MT19937.
type pyRandom struct {
	mt    [624]uint32
	index int
}

func newPyRandomInt(seed int64) *pyRandom {
	r := &pyRandom{}
	r.seedInt(seed)
	return r
}

func newPyRandomString(s string) *pyRandom {
	r := &pyRandom{}
	r.seedString(s)
	return r
}

func (r *pyRandom) initGenrand(s uint32) {
	r.mt[0] = s
	for i := 1; i < 624; i++ {
		r.mt[i] = 1812433253*(r.mt[i-1]^(r.mt[i-1]>>30)) + uint32(i)
	}
	r.index = 624
}

func (r *pyRandom) initByArray(key []uint32) {
	r.initGenrand(19650218)
	i, j := 1, 0
	k := 624
	if len(key) > k {
		k = len(key)
	}
	for ; k > 0; k-- {
		r.mt[i] = (r.mt[i] ^ ((r.mt[i-1] ^ (r.mt[i-1] >> 30)) * 1664525)) + key[j] + uint32(j)
		i++
		j++
		if i >= 624 {
			r.mt[0] = r.mt[623]
			i = 1
		}
		if j >= len(key) {
			j = 0
		}
	}
	for k = 623; k > 0; k-- {
		r.mt[i] = (r.mt[i] ^ ((r.mt[i-1] ^ (r.mt[i-1] >> 30)) * 1566083941)) - uint32(i)
		i++
		if i >= 624 {
			r.mt[0] = r.mt[623]
			i = 1
		}
	}
	r.mt[0] = 0x80000000
}

// seedInt mirrors CPython's random_seed for an int: the absolute value split
// into little-endian 32-bit words, zero becoming a single zero word.
func (r *pyRandom) seedInt(n int64) {
	if n < 0 {
		n = -n
	}
	if n == 0 {
		r.initByArray([]uint32{0})
		return
	}
	var key []uint32
	v := uint64(n)
	for v > 0 {
		key = append(key, uint32(v&0xffffffff))
		v >>= 32
	}
	r.initByArray(key)
}

// seedString mirrors CPython's random_seed for bytes/str:
// int.from_bytes(a + sha512(a).digest(), "big") then seed as an int
// (LSB-first 32-bit words).
func (r *pyRandom) seedString(s string) {
	raw := []byte(s)
	sum := sha512.Sum512(raw)
	all := append(append([]byte(nil), raw...), sum[:]...)
	n := new(big.Int).SetBytes(all)
	if n.Sign() == 0 {
		r.initByArray([]uint32{0})
		return
	}
	mask := big.NewInt(0xffffffff)
	var tmp big.Int
	var key []uint32
	for n.Sign() > 0 {
		tmp.And(n, mask)
		key = append(key, uint32(tmp.Uint64()))
		n.Rsh(n, 32)
	}
	r.initByArray(key)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func (r *pyRandom) genrandUint32() uint32 {
	if r.index >= 624 {
		r.twist()
	}
	y := r.mt[r.index]
	r.index++
	y ^= y >> 11
	y ^= (y << 7) & 0x9d2c5680
	y ^= (y << 15) & 0xefc60000
	y ^= y >> 18
	return y
}

func (r *pyRandom) twist() {
	for i := 0; i < 624; i++ {
		y := (r.mt[i] & 0x80000000) + (r.mt[(i+1)%624] & 0x7fffffff)
		r.mt[i] = r.mt[(i+397)%624] ^ (y >> 1)
		if y%2 != 0 {
			r.mt[i] ^= 0x9908b0df
		}
	}
	r.index = 0
}

// getrandbits mirrors CPython's getrandbits for k <= 32 (the only width
// randbelow needs for the label and domain counts this package shuffles).
func (r *pyRandom) getrandbits(k int) uint32 {
	if k <= 0 {
		return 0
	}
	if k >= 32 {
		return r.genrandUint32()
	}
	return r.genrandUint32() >> uint(32-k)
}

// randbelow mirrors CPython's _randbelow_with_getrandbits.
func (r *pyRandom) randbelow(n int) int {
	if n <= 0 {
		return 0
	}
	k := 0
	for v := n; v > 0; v >>= 1 {
		k++
	}
	for {
		x := int(r.getrandbits(k))
		if x < n {
			return x
		}
	}
}

// Shuffle mirrors random.Random.shuffle: Fisher-Yates from the end.
func (r *pyRandom) Shuffle(items []string) {
	for i := len(items) - 1; i > 0; i-- {
		j := r.randbelow(i + 1)
		items[i], items[j] = items[j], items[i]
	}
}

// ShuffleStringSeed shuffles items in place using CPython's MT19937 seeded
// with seed (matching random.Random(seed).shuffle(items)).
func ShuffleStringSeed(seed string, items []string) {
	newPyRandomString(seed).Shuffle(items)
}
