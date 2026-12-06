package remotertp

import (
	"bytes"
	"testing"
)

// gfRefMul is the textbook definition of multiplication in GF(2^8) modulo the
// primitive polynomial x^8+x^4+x^3+x^2+1 (0x11d): shift-and-add of polynomials
// over GF(2). It shares no table and no code with the product's exp/log lookup.
func gfRefMul(a, b byte) byte {
	var acc uint16
	x, y := uint16(a), uint16(b)
	for y != 0 {
		if y&1 != 0 {
			acc ^= x
		}
		x <<= 1
		if x&0x100 != 0 {
			x ^= 0x11d
		}
		y >>= 1
	}
	return byte(acc)
}

// TestProof_GF256MulAgreesWithPolynomialDefinition proves the table-driven
// gfMul equals polynomial multiplication mod 0x11d.
// Domain: every ordered pair (a, b) of bytes, 256*256 = 65,536 cases.
func TestProof_GF256MulAgreesWithPolynomialDefinition(t *testing.T) {
	for a := 0; a < 256; a++ {
		for b := 0; b < 256; b++ {
			if got, want := gfMul(byte(a), byte(b)), gfRefMul(byte(a), byte(b)); got != want {
				t.Fatalf("gfMul(%#02x, %#02x) = %#02x, polynomial definition gives %#02x", a, b, got, want)
			}
		}
	}
}

// TestProof_GF256MulCommutativeIdentityZero proves a*b == b*a, a*1 == a,
// a*0 == 0, and that the field has no zero divisors.
// Domain: every ordered pair of bytes, 65,536 cases.
func TestProof_GF256MulCommutativeIdentityZero(t *testing.T) {
	for a := 0; a < 256; a++ {
		x := byte(a)
		if gfMul(x, 1) != x || gfMul(1, x) != x {
			t.Fatalf("1 is not the multiplicative identity for %#02x", a)
		}
		if gfMul(x, 0) != 0 || gfMul(0, x) != 0 {
			t.Fatalf("0 does not annihilate %#02x", a)
		}
		for b := 0; b < 256; b++ {
			y := byte(b)
			p := gfMul(x, y)
			if p != gfMul(y, x) {
				t.Fatalf("mul not commutative for (%#02x, %#02x)", a, b)
			}
			if (p == 0) != (x == 0 || y == 0) {
				t.Fatalf("zero divisor: %#02x * %#02x = %#02x", a, b, p)
			}
		}
	}
}

// TestProof_GF256MulAssociative proves (a*b)*c == a*(b*c).
// Domain: every ordered triple of bytes, 256^3 = 16,777,216 cases.
func TestProof_GF256MulAssociative(t *testing.T) {
	for a := 0; a < 256; a++ {
		for b := 0; b < 256; b++ {
			ab := gfMul(byte(a), byte(b))
			for c := 0; c < 256; c++ {
				if gfMul(ab, byte(c)) != gfMul(byte(a), gfMul(byte(b), byte(c))) {
					t.Fatalf("mul not associative for (%#02x, %#02x, %#02x)", a, b, c)
				}
			}
		}
	}
}

// TestProof_GF256MulDistributesOverAdd proves a*(b^c) == a*b ^ a*c, where
// addition in GF(2^8) is XOR.
// Domain: every ordered triple of bytes, 256^3 = 16,777,216 cases.
func TestProof_GF256MulDistributesOverAdd(t *testing.T) {
	for a := 0; a < 256; a++ {
		for b := 0; b < 256; b++ {
			ab := gfMul(byte(a), byte(b))
			for c := 0; c < 256; c++ {
				if gfMul(byte(a), byte(b)^byte(c)) != ab^gfMul(byte(a), byte(c)) {
					t.Fatalf("mul does not distribute for (%#02x, %#02x, %#02x)", a, b, c)
				}
			}
		}
	}
}

// TestProof_GF256EveryNonZeroElementHasAUniqueInverse proves a*inv(a) == 1,
// inv(inv(a)) == a, that the inverse is the only element with that property,
// and the documented convention inv(0) == 0.
// Domain: all 256 bytes, with uniqueness checked against all 256 candidates
// (65,536 products).
func TestProof_GF256EveryNonZeroElementHasAUniqueInverse(t *testing.T) {
	if gfInv(0) != 0 {
		t.Fatalf("gfInv(0) = %#02x, want the 0 sentinel", gfInv(0))
	}
	for a := 1; a < 256; a++ {
		x := byte(a)
		inv := gfInv(x)
		if inv == 0 {
			t.Fatalf("gfInv(%#02x) = 0", a)
		}
		if gfMul(x, inv) != 1 || gfMul(inv, x) != 1 {
			t.Fatalf("%#02x * gfInv(%#02x) != 1", a, a)
		}
		if gfInv(inv) != x {
			t.Fatalf("gfInv is not an involution at %#02x", a)
		}
		for cand := 0; cand < 256; cand++ {
			if gfMul(x, byte(cand)) == 1 && byte(cand) != inv {
				t.Fatalf("%#02x has a second inverse %#02x besides %#02x", a, cand, inv)
			}
		}
	}
}

// TestProof_GF256ExpLogTablesAreConsistent proves the exp/log tables describe
// a generator of order 255, that the 512-entry exp table is its periodic
// extension, and that no lookup performed by gfMul, gfInv or gfMulAddSlice can
// index outside the table.
// Domain: all 512 exp entries, all 256 log entries, and the two extreme index
// sums.
func TestProof_GF256ExpLogTablesAreConsistent(t *testing.T) {
	var seen [256]bool
	for i := 0; i < 255; i++ {
		v := gf256Exp[i]
		if v == 0 {
			t.Fatalf("exp[%d] == 0: 0 is not a power of the generator", i)
		}
		if seen[v] {
			t.Fatalf("exp[%d] = %#02x repeats inside one period: generator order < 255", i, v)
		}
		seen[v] = true
		if int(gf256Log[v]) != i {
			t.Fatalf("log[exp[%d]] = %d", i, gf256Log[v])
		}
	}
	for a := 1; a < 256; a++ {
		if !seen[a] {
			t.Fatalf("%#02x is not a power of the generator", a)
		}
		if gf256Exp[gf256Log[a]] != byte(a) {
			t.Fatalf("exp[log[%#02x]] = %#02x", a, gf256Exp[gf256Log[a]])
		}
		if gf256Log[a] > 254 {
			t.Fatalf("log[%#02x] = %d, outside 0..254", a, gf256Log[a])
		}
	}
	for i := 0; i < len(gf256Exp); i++ {
		if gf256Exp[i] != gf256Exp[i%255] {
			t.Fatalf("exp[%d] = %#02x is not the periodic extension of exp[%d] = %#02x", i, gf256Exp[i], i%255, gf256Exp[i%255])
		}
	}
	// gfMul and gfMulAddSlice index exp[log a + log b] <= 254+254; gfInv
	// indexes exp[255 - log a] in 1..255. Both must be inside the table.
	if maxIdx := 254 + 254; maxIdx >= len(gf256Exp) {
		t.Fatalf("largest product index %d overflows the %d-entry exp table", maxIdx, len(gf256Exp))
	}
}

// TestProof_GF256MulAddSliceEqualsScalarDefinition proves the slice kernel
// used by the encoder and by Gaussian elimination (including its coeff==0 and
// coeff==1 fast paths and its zero-byte skip) computes dst[i] ^= coeff*src[i]
// for every input, and never writes outside len(src).
// Domain: every (coeff, src byte, initial dst byte) triple, 256^3 =
// 16,777,216 cases.
func TestProof_GF256MulAddSliceEqualsScalarDefinition(t *testing.T) {
	const n = 256 * 256
	src := make([]byte, n)
	init := make([]byte, n+1)
	for i := 0; i < n; i++ {
		src[i] = byte(i)
		init[i] = byte(i >> 8)
	}
	init[n] = 0xa5 // guard byte past len(src)
	dst := make([]byte, n+1)
	for c := 0; c < 256; c++ {
		var ref [256]byte // c*b for every b, from the polynomial definition
		for b := 0; b < 256; b++ {
			ref[b] = gfRefMul(byte(c), byte(b))
		}
		copy(dst, init)
		gfMulAddSlice(dst, src, byte(c))
		if dst[n] != 0xa5 {
			t.Fatalf("coeff %#02x: wrote past len(src)", c)
		}
		for i := 0; i < n; i++ {
			if want := init[i] ^ ref[src[i]]; dst[i] != want {
				t.Fatalf("coeff %#02x src %#02x dst %#02x: got %#02x want %#02x", c, src[i], init[i], dst[i], want)
			}
		}
	}
}

// TestProof_CauchyCoefficientsAreNonZero proves no coefficient the encoder or
// decoder can request is zero (a zero coefficient would silently drop a source
// packet from a parity row).
// Domain: parity rows 0..15 x columns 0..15 as documented on cauchyCoeff,
// 256 cases; the wire format only uses rows 0..4.
func TestProof_CauchyCoefficientsAreNonZero(t *testing.T) {
	for row := 0; row < 16; row++ {
		for col := 0; col < 16; col++ {
			c := cauchyCoeff(row, col)
			if c == 0 {
				t.Fatalf("cauchyCoeff(%d, %d) == 0", row, col)
			}
			if row == 0 && c != 1 {
				t.Fatalf("row 0 must be the all-ones XOR row, got %#02x at column %d", c, col)
			}
		}
	}
}

// subsetsOfSize calls fn with every size-k subset of {0..n-1}, in
// lexicographic order. The slice passed to fn is reused between calls.
func subsetsOfSize(n, k int, fn func(idx []int)) {
	idx := make([]int, k)
	var rec func(start, depth int)
	rec = func(start, depth int) {
		if depth == k {
			fn(idx)
			return
		}
		for i := start; i <= n-(k-depth); i++ {
			idx[depth] = i
			rec(i+1, depth+1)
		}
	}
	rec(0, 0)
}

// TestProof_CauchyEverySquareSubmatrixIsInvertible proves the property the
// decoder relies on when it picks an arbitrary set of m received parity rows
// to repair m missing columns: every square submatrix of the 5x16 coefficient
// matrix (the all-ones row 0 plus Cauchy rows 1..4) is invertible, and
// solveGF256LinearSystem finds the inverse.
// The certificate is checked independently of the solver: A * X == I using the
// polynomial-definition multiply.
// Domain: every non-empty row subset of {0..4} paired with every equally
// sized column subset of {0..15}: sum over m=1..5 of C(5,m)*C(16,m) = 20,348
// matrices.
func TestProof_CauchyEverySquareSubmatrixIsInvertible(t *testing.T) {
	checked := 0
	for m := 1; m <= 5; m++ {
		subsetsOfSize(5, m, func(rows []int) {
			rowsCopy := append([]int(nil), rows...)
			subsetsOfSize(16, m, func(cols []int) {
				checked++
				orig := make([][]byte, m)
				a := make([][]byte, m)
				x := make([][]byte, m)
				for i := 0; i < m; i++ {
					orig[i] = make([]byte, m)
					for j := 0; j < m; j++ {
						orig[i][j] = cauchyCoeff(rowsCopy[i], cols[j])
					}
					a[i] = append([]byte(nil), orig[i]...)
					x[i] = make([]byte, m)
					x[i][i] = 1
				}
				if !solveGF256LinearSystem(a, x) {
					t.Fatalf("rows %v cols %v: solver reports a singular matrix", rowsCopy, cols)
				}
				for i := 0; i < m; i++ {
					for j := 0; j < m; j++ {
						var acc byte
						for k := 0; k < m; k++ {
							acc ^= gfRefMul(orig[i][k], x[k][j])
						}
						want := byte(0)
						if i == j {
							want = 1
						}
						if acc != want {
							t.Fatalf("rows %v cols %v: A*X != I at (%d,%d)", rowsCopy, cols, i, j)
						}
					}
				}
			})
		})
	}
	if checked != 20348 {
		t.Fatalf("enumerated %d submatrices, want 20348", checked)
	}
}

// TestProof_GF256SolverRejectsEverySingularTwoByTwo proves the solver never
// reports success for a singular matrix, so the decoder cannot emit packets
// from an unsolvable system.
// Domain: every 2x2 matrix [[p q] [s*p s*q]] over GF(256), i.e. every
// (p, q, s) triple, 256^3 = 16,777,216 matrices. Every singular 2x2 matrix
// with a non-zero first row has exactly this form.
func TestProof_GF256SolverRejectsEverySingularTwoByTwo(t *testing.T) {
	a := [][]byte{make([]byte, 2), make([]byte, 2)}
	b := [][]byte{make([]byte, 1), make([]byte, 1)}
	for p := 0; p < 256; p++ {
		for q := 0; q < 256; q++ {
			for s := 0; s < 256; s++ {
				a[0][0], a[0][1] = byte(p), byte(q)
				a[1][0], a[1][1] = gfMul(byte(s), byte(p)), gfMul(byte(s), byte(q))
				b[0][0], b[1][0] = 1, 2
				if solveGF256LinearSystem(a, b) {
					t.Fatalf("solver accepted singular matrix [[%#02x %#02x] %#02x*row0]", p, q, s)
				}
			}
		}
	}
}

// TestProof_FECRowZeroIsPlainXORParity proves the wire-compatibility claim in
// the file header: parity row 0 is bit-for-bit the XOR of the zero-padded
// source packets and the XOR of their 16-bit lengths.
// Domain: every window size k in 2..16 with 16 deterministic length layouts
// each (240 windows); the equality itself is linear, so it holds per byte.
func TestProof_FECRowZeroIsPlainXORParity(t *testing.T) {
	for k := 2; k <= 16; k++ {
		for layout := 0; layout < 16; layout++ {
			pkts := make([][]byte, k)
			maxLen := 0
			for i := range pkts {
				n := 1 + (i*37+layout*101+k*7)%700
				pkts[i] = make([]byte, n)
				for j := range pkts[i] {
					pkts[i][j] = byte(i*131 + j*17 + layout*29 + 1)
				}
				maxLen = max(maxLen, n)
			}
			got := encodeRemoteHostCauchyFECPacket(uint16(0xfff0+k), 0, pkts)
			wantBody := make([]byte, maxLen)
			var wantLen uint16
			for _, p := range pkts {
				wantLen ^= uint16(len(p))
				for j, v := range p {
					wantBody[j] ^= v
				}
			}
			if len(got) != RemoteHostFECHeaderSize+maxLen {
				t.Fatalf("k=%d layout=%d: parity length %d, want %d", k, layout, len(got), RemoteHostFECHeaderSize+maxLen)
			}
			if gotLen := uint16(got[4])<<8 | uint16(got[5]); gotLen != wantLen {
				t.Fatalf("k=%d layout=%d: length parity %#04x, want %#04x", k, layout, gotLen, wantLen)
			}
			if !bytes.Equal(got[RemoteHostFECHeaderSize:], wantBody) {
				t.Fatalf("k=%d layout=%d: row 0 body is not the XOR of the sources", k, layout)
			}
		}
	}
}
