package media

// Pure-Go ITU-T G.722 (64 kbps SB-ADPCM) encoder/decoder for 16 kHz wideband audio
// and 2:1 decimation/interpolation helpers for 8 kHz PBX mixing and recording.

var g722QMF = [24]int{
	3, -11, 12, 32, -210, 951, 3876, -805,
	-362, 156, 53, -11, -11, 53, 156, -362,
	-805, 3876, 951, -210, 32, 12, -11, 3,
}

var (
	q6 = [32]int{
		0, 35, 72, 110, 150, 190, 233, 276,
		323, 370, 422, 473, 530, 587, 650, 714,
		786, 858, 940, 1023, 1121, 1219, 1339, 1458,
		1612, 1765, 1980, 2195, 2557, 2919, 0, 0,
	}
	iln = [32]int{
		0, 63, 62, 31, 30, 29, 28, 27,
		26, 25, 24, 23, 22, 21, 20, 19,
		18, 17, 16, 15, 14, 13, 12, 11,
		10, 9, 8, 7, 6, 5, 4, 0,
	}
	ilp = [32]int{
		0, 61, 60, 59, 58, 57, 56, 55,
		54, 53, 52, 51, 50, 49, 48, 47,
		46, 45, 44, 43, 42, 41, 40, 39,
		38, 37, 36, 35, 34, 33, 32, 0,
	}
	wl   = [8]int{-60, -30, 58, 172, 334, 538, 1198, 3042}
	rl42 = [16]int{0, 7, 6, 5, 4, 3, 2, 1, 7, 6, 5, 4, 3, 2, 1, 0}
	ilb  = [32]int{
		2048, 2093, 2139, 2186, 2233, 2282, 2332, 2383,
		2435, 2489, 2543, 2599, 2656, 2714, 2774, 2834,
		2896, 2960, 3025, 3091, 3158, 3228, 3298, 3371,
		3444, 3520, 3597, 3676, 3756, 3838, 3922, 4008,
	}
	qq4 = [16]int{0, -20456, -12896, -8968, -6288, -4240, -2584, -1200, 20456, 12896, 8968, 6288, 4240, 2584, 1200, 0}
	qq6 = [64]int{
		-136, -136, -136, -136, -24808, -21904, -19008, -16704,
		-14984, -13512, -12280, -11192, -10232, -9360, -8576, -7856,
		-7192, -6576, -6000, -5456, -4944, -4464, -4008, -3576,
		-3168, -2776, -2400, -2032, -1688, -1360, -1040, -728,
		24808, 21904, 19008, 16704, 14984, 13512, 12280, 11192,
		10232, 9360, 8576, 7856, 7192, 6576, 6000, 5456,
		4944, 4464, 4008, 3576, 3168, 2776, 2400, 2032,
		1688, 1360, 1040, 728, 432, 136, -432, -136,
	}
	ihm = [4]int{0, 1, 0, 1}
	wh  = [3]int{0, -214, 798}
	qh  = [4]int{-7408, -1616, 7408, 1616}
)

type g722Band struct {
	r, a, ap, p, d, b, bp, sg [7]int
	s, sp, sz, nb, det        int
}

func (b *g722Band) init(detInit int) {
	*b = g722Band{det: detInit}
}

func (b *g722Band) block4(d int) {
	var wd1, wd2, wd3, i int
	b.d[0] = d
	b.r[0] = sat16(b.s + b.d[0])
	b.p[0] = sat16(b.sz + b.d[0])
	for i = 0; i < 3; i++ {
		if b.p[i] >= 0 {
			b.sg[i] = 1
		} else {
			b.sg[i] = -1
		}
	}
	wd1 = sat16(b.a[1] << 2)
	if b.sg[0] == b.sg[1] {
		wd2 = -wd1
	} else {
		wd2 = wd1
	}
	if wd2 > 32767 {
		wd2 = 32767
	}
	wd3 = (wd2 >> 7) + 128
	if b.sg[0] != b.sg[2] {
		wd3 = -wd3
	}
	wd3 += (b.a[2] * 32512) >> 15
	if wd3 > 12288 {
		wd3 = 12288
	} else if wd3 < -12288 {
		wd3 = -12288
	}
	b.ap[2] = wd3

	if b.sg[0] == b.sg[1] {
		wd1 = 192
	} else {
		wd1 = -192
	}
	wd2 = (b.a[1] * 32640) >> 15
	b.ap[1] = wd1 + wd2
	wd3 = (15360 - b.ap[2])
	if b.ap[1] > wd3 {
		b.ap[1] = wd3
	} else if b.ap[1] < -wd3 {
		b.ap[1] = -wd3
	}

	if d == 0 {
		wd1 = 0
	} else {
		wd1 = 128
	}
	for i = 1; i <= 6; i++ {
		if b.sg[i] == b.sg[0] {
			wd2 = wd1
		} else {
			wd2 = -wd1
		}
		wd3 = (b.b[i] * 32640) >> 15
		b.bp[i] = wd2 + wd3
	}

	for i = 6; i >= 1; i-- {
		b.d[i] = b.d[i-1]
		b.b[i] = b.bp[i]
		b.sg[i] = b.sg[i-1]
	}
	for i = 2; i >= 1; i-- {
		b.r[i] = b.r[i-1]
		b.p[i] = b.p[i-1]
		b.a[i] = b.ap[i]
	}

	b.sz = 0
	for i = 6; i >= 1; i-- {
		b.sz += (b.b[i] * b.d[i]) >> 14
	}
	b.sp = 0
	for i = 2; i >= 1; i-- {
		b.sp += (b.a[i] * b.r[i]) >> 14
	}
	b.s = b.sp + b.sz
}

func sat16(x int) int {
	if x > 32767 {
		return 32767
	}
	if x < -32768 {
		return -32768
	}
	return x
}

func g722QMFSynthesis(rlow, rhigh int, x *[24]int) (int16, int16) {
	copy(x[2:], x[:22])
	x[0] = rlow + rhigh
	x[1] = rlow - rhigh
	var out1, out2 int
	for i := 0; i < 12; i++ {
		out1 += x[2*i] * g722QMF[2*i]
		out2 += x[2*i+1] * g722QMF[2*i+1]
	}
	return int16(sat16(out1 >> 11)), int16(sat16(out2 >> 11))
}

func g722QMFAnalysis(s0, s1 int16, x *[24]int) (int, int) {
	copy(x[2:], x[:22])
	x[0] = int(s1)
	x[1] = int(s0)
	var even, odd int
	for i := 0; i < 12; i++ {
		even += x[2*i] * g722QMF[2*i]
		odd += x[2*i+1] * g722QMF[2*i+1]
	}
	return (even + odd) >> 12, (even - odd) >> 12
}

// G722Codec holds state for ITU-T G.722 64 kbps encoding and decoding.
type G722Codec struct {
	band [2]g722Band
	qmf  [24]int
}

// NewG722Codec creates a new G.722 64 kbps encoder or decoder instance.
func NewG722Codec() *G722Codec {
	c := &G722Codec{}
	c.band[0].init(32)
	c.band[1].init(8)
	return c
}

// Decode decodes G.722 bytes into 16 kHz linear PCM samples (2 samples per byte).
func (c *G722Codec) Decode(data []byte) []int16 {
	out := make([]int16, 0, len(data)*2)
	for _, code := range data {
		ih := int((code >> 6) & 0x03)
		il := int(code & 0x3F)

		dlowt := (c.band[0].det * qq6[il]) >> 15
		rlow := c.band[0].s + dlowt

		wd1 := rl42[il>>2]
		c.band[0].nb += wl[wd1]
		if c.band[0].nb < 0 {
			c.band[0].nb = 0
		} else if c.band[0].nb > 18432 {
			c.band[0].nb = 18432
		}
		wd2 := c.band[0].nb >> 7
		c.band[0].det = ilb[wd2&0x1F] >> (10 - (wd2 >> 5))
		c.band[0].block4((c.band[0].det * qq4[il>>2]) >> 15)

		dhigh := (c.band[1].det * qh[ih]) >> 15
		rhigh := c.band[1].s + dhigh
		c.band[1].nb += wh[ihm[ih]]
		if c.band[1].nb < 0 {
			c.band[1].nb = 0
		} else if c.band[1].nb > 22528 {
			c.band[1].nb = 22528
		}
		wd2h := c.band[1].nb >> 7
		c.band[1].det = ilb[wd2h&0x1F] >> (10 - (wd2h >> 5))
		c.band[1].block4(dhigh)

		s0, s1 := g722QMFSynthesis(rlow, rhigh, &c.qmf)
		out = append(out, s0, s1)
	}
	return out
}

// Encode encodes 16 kHz linear PCM samples (even count) into G.722 bytes.
func (c *G722Codec) Encode(samples []int16) []byte {
	out := make([]byte, 0, len(samples)/2)
	for i := 0; i+1 < len(samples); i += 2 {
		xlow, xhigh := g722QMFAnalysis(samples[i], samples[i+1], &c.qmf)
		el := sat16(xlow - c.band[0].s)
		wd := el
		if el < 0 {
			wd = -el
		}
		var sil int
		for sil = 1; sil < 30; sil++ {
			if wd < ((c.band[0].det * q6[sil]) >> 11) {
				break
			}
		}
		var il int
		if el >= 0 {
			il = ilp[sil]
		} else {
			il = iln[sil]
		}
		wd1 := rl42[il>>2]
		c.band[0].nb += wl[wd1]
		if c.band[0].nb < 0 {
			c.band[0].nb = 0
		} else if c.band[0].nb > 18432 {
			c.band[0].nb = 18432
		}
		wd2 := c.band[0].nb >> 7
		c.band[0].det = ilb[wd2&0x1F] >> (10 - (wd2 >> 5))
		c.band[0].block4((c.band[0].det * qq4[il>>2]) >> 15)

		eh := sat16(xhigh - c.band[1].s)
		wdh := eh
		if eh < 0 {
			wdh = -eh
		}
		ih := 0
		if wdh >= ((c.band[1].det * 564) >> 12) {
			ih = 1
		}
		if eh >= 0 {
			ih |= 2
		}
		dhigh := (c.band[1].det * qh[ih]) >> 15
		c.band[1].nb += wh[ihm[ih]]
		if c.band[1].nb < 0 {
			c.band[1].nb = 0
		} else if c.band[1].nb > 22528 {
			c.band[1].nb = 22528
		}
		wd2h := c.band[1].nb >> 7
		c.band[1].det = ilb[wd2h&0x1F] >> (10 - (wd2h >> 5))
		c.band[1].block4(dhigh)

		out = append(out, byte((ih<<6)|(il&0x3F)))
	}
	return out
}

// DecodeG722To8kHz decodes G.722 payload (16 kHz) and decimates 2:1 to 8 kHz linear PCM.
func DecodeG722To8kHz(payload []byte) []int16 {
	pcm16 := NewG722Codec().Decode(payload)
	out := make([]int16, 0, len(pcm16)/2)
	for i := 0; i+1 < len(pcm16); i += 2 {
		out = append(out, int16((int32(pcm16[i])+int32(pcm16[i+1]))/2))
	}
	return out
}
