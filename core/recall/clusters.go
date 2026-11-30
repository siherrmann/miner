package recall

import (
	"context"
	"math"

	"github.com/siherrmann/miner/core/feed"
)

// The e-means clusters of the cloud (the preselection of the rows a question scores).
const (
	clusterRows = 256   // rows per cluster the number of clusters aims at (k = a power of two near n / clusterRows)
	clustersMin = 16    // fewest clusters
	clustersMax = 4096  // most clusters
	batchRows   = 16384 // rows per e-means batch
	epochs      = 3     // passes over the rows
	stepPeak    = 0.5   // EMA step of the first batch; it falls with a cosine to stepFloor of it
	stepFloor   = 0.1   // share of the peak step the cosine ends at
	reviveEvery = 5     // batches between two revivals of dead clusters
	reviveShare = 0.1   // a cluster below this share of the mean count is revived
)

// clusterCount is the number of e-means clusters of n rows: the power of two nearest n / clusterRows, within [clustersMin, clustersMax], never
// more than n.
func clusterCount(n int) int {
	k := clustersMin
	for k < clustersMax && k*clusterRows*3/2 < n {
		k <<= 1
	}
	return max(1, min(k, n))
}

// clusters partitions the rows with e-means (arXiv 2611.09501: k-means driven by exponential moving averages of the cluster sums and counts
// over mini-batches): clusterCount(n) clusters started at rows spread evenly over the cloud, epochs passes in batches of batchRows rows in a
// fixed shuffled order, the step falling with a cosine from stepPeak to stepFloor of it, dead clusters revived every reviveEvery batches, the
// mean of the last epoch's rows as the final centroids. Then every row goes to its nearest centroid, the rows are listed by cluster (listOff,
// listRow), and the centroids are kept unit-normalised as halves (cenH) for the preselection of a question.
func (c *cloud) clusters(ctx context.Context) error {
	n, d := c.n, c.d
	k := clusterCount(n)
	c.k = k
	b := min(batchRows, n)
	start := make([]int32, k)
	for j := range start {
		start[j] = int32(j * n / k) // #nosec G115 -- j < k, so j*n/k < n, and n <= maxRows fits an int32 (rowOffset, object.check)
	}
	cen := make([]float32, k*d)
	for j, r := range c.floats(start) {
		copy(cen[j*d:], r)
	}
	sum := append([]float32(nil), cen...)
	cnt := make([]float32, k)
	for j := range cnt {
		cnt[j] = 1
	}
	last, lastCnt := make([]float32, k*d), make([]float32, k)
	total := epochs * ((n + b - 1) / b)
	step := 0
	order := make([]int32, n)
	for e := 0; e < epochs; e++ {
		shuffle(order, uint64(e+1))
		for b0 := 0; b0 < n; b0 += b {
			if err := ctx.Err(); err != nil {
				return err
			}
			m := min(b, n-b0)
			xb := c.floats(order[b0 : b0+m])
			vals, off := byCluster(assign(xb, cen, k), k)
			alpha := float32(stepPeak * (stepFloor + (1-stepFloor)*0.5*(1+math.Cos(math.Pi*float64(step)/float64(total)))))
			scale := float32(n) / float32(m)
			emaUpdate(xb, vals, off, cen, sum, cnt, last, alpha, scale, e == epochs-1)
			emaCount(off, cnt, lastCnt, alpha, scale, e == epochs-1)
			step++
			if step%reviveEvery == 0 {
				revive(cen, sum, cnt, d)
			}
		}
	}
	for j := 0; j < k; j++ {
		if !(lastCnt[j] > 0) {
			continue
		}
		for col := 0; col < d; col++ {
			cen[j*d+col] = last[j*d+col] / lastCnt[j]
		}
	}
	asg := make([]int32, 0, n)
	all := make([]int32, b)
	for b0 := 0; b0 < n; b0 += b {
		if err := ctx.Err(); err != nil {
			return err
		}
		m := min(b, n-b0)
		for i := range all[:m] {
			all[i] = int32(b0 + i)
		}
		asg = append(asg, assign(c.floats(all[:m]), cen, k)...)
	}
	c.listRow, c.listOff = byCluster(asg, k)
	// the centroids for the questions: unit-normalised, as halves
	zeros := make([]float32, d)
	c.cenH = make([]uint16, k*d)
	for j := 0; j < k; j++ {
		x := cen[j*d : (j+1)*d]
		inv := norm(x, zeros)
		for col, v := range x {
			c.cenH[j*d+col] = feed.HalfFromFloat32((v - zeros[col]) * inv)
		}
	}
	return nil
}

// assign returns the nearest centroid of every row of xb: the one with the largest x . c - |c|^2 / 2, where x . c is taken with the centroid as
// halves (as the device did) and |c|^2 with its floats; of equal ones the first.
func assign(xb [][]float32, cen []float32, k int) []int32 {
	d := len(cen) / k
	cenF := floatRows(make([]float32, k*d), d)
	cnorm := make([]float32, k)
	for j := range cenF {
		x := cen[j*d : (j+1)*d]
		var s float32
		for col, v := range x {
			cenF[j][col] = h2f(feed.HalfFromFloat32(v))
			s += v * v
		}
		cnorm[j] = s
	}
	asg := make([]int32, len(xb))
	parallel(len(xb), 16, func(lo, hi int) {
		best := make([]float32, hi-lo)
		for i := range best {
			best[i] = float32(math.Inf(-1))
		}
		bi := asg[lo:hi]
		dots(xb[lo:hi], cenF, func(i, j int, s float32) {
			if v := s - 0.5*cnorm[j]; v > best[i] {
				best[i], bi[i] = v, int32(j) // #nosec G115 -- j is a cluster, below k <= clustersMax
			}
		})
	})
	return asg
}

// byCluster lists the positions 0..len(asg)-1 by their cluster, in their order inside a cluster (vals), with the start of every cluster in off
// ([k+1]).
func byCluster(asg []int32, k int) (vals, off []int32) {
	off = make([]int32, k+1)
	for _, j := range asg {
		off[j+1]++
	}
	for j := 0; j < k; j++ {
		off[j+1] += off[j]
	}
	vals = make([]int32, len(asg))
	next := append([]int32(nil), off[:k]...)
	for i, j := range asg {
		vals[next[j]] = int32(i)
		next[j]++
	}
	return vals, off
}

// emaUpdate moves the sums of every cluster toward the batch (xb, its rows by cluster vals/off) by the step alpha, the batch counted scale
// times (it stands for the whole cloud), and makes the centroids the new means; in the last epoch it also adds the batch to last.
func emaUpdate(xb [][]float32, vals, off []int32, cen, sum, cnt, last []float32, alpha, scale float32, lastEpoch bool) {
	k, d := len(cnt), len(cen)/len(cnt)
	parallel(k, 1, func(lo, hi int) {
		sb := make([]float32, d)
		for j := lo; j < hi; j++ {
			ja, jb := int(off[j]), int(off[j+1])
			cn := (1-alpha)*cnt[j] + alpha*float32(jb-ja)*scale
			clear(sb)
			for t := ja; t < jb; t++ {
				x := xb[vals[t]]
				for col := range sb {
					sb[col] += x[col]
				}
			}
			for col := 0; col < d; col++ {
				o := j*d + col
				sn := (1-alpha)*sum[o] + alpha*sb[col]*scale
				sum[o] = sn
				if cn > 1e-9 {
					cen[o] = sn / cn
				}
				if lastEpoch {
					last[o] += sb[col]
				}
			}
		}
	})
}

// emaCount moves the counts of the clusters toward the batch's (off) as emaUpdate moved their sums.
func emaCount(off []int32, cnt, lastCnt []float32, alpha, scale float32, lastEpoch bool) {
	for j := range cnt {
		nb := float32(off[j+1] - off[j])
		cnt[j] = (1-alpha)*cnt[j] + alpha*nb*scale
		if lastEpoch {
			lastCnt[j] += nb
		}
	}
}

// revive restarts every cluster whose count fell below reviveShare of the mean count next to the largest cluster: the largest one's centroid,
// moved by 1e-4 (down in the even, up in the odd columns), with half of its count and sum.
func revive(cen, sum, cnt []float32, d int) {
	k := len(cnt)
	var total float32
	for _, v := range cnt {
		total += v
	}
	floor := float32(reviveShare) * total / float32(k)
	for j := 0; j < k; j++ {
		if !(cnt[j] < floor) {
			continue
		}
		donor := 0
		for o := 1; o < k; o++ {
			if cnt[o] > cnt[donor] {
				donor = o
			}
		}
		if donor == j {
			continue
		}
		half := 0.5 * cnt[donor]
		for col := 0; col < d; col++ {
			v := cen[donor*d+col]
			cj := v - 1e-4
			if col&1 != 0 {
				cj = v + 1e-4
			}
			cen[j*d+col] = cj
			sum[j*d+col] = cj * half
			sum[donor*d+col] = v * half
		}
		cnt[donor], cnt[j] = half, half
	}
}

// shuffle fills order with 0..len-1 in the fixed pseudo-random order of the seed (Fisher-Yates with a 64-bit LCG): the batches of an epoch.
func shuffle(order []int32, seed uint64) {
	for i := range order {
		order[i] = int32(i)
	}
	x := seed*6364136223846793005 + 1442695040888963407
	for i := len(order) - 1; i > 0; i-- {
		x = x*6364136223846793005 + 1442695040888963407
		j := int((x >> 33) % uint64(i+1)) // #nosec G115 -- the remainder is at most i, an int
		order[i], order[j] = order[j], order[i]
	}
}
