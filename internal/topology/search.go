// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package topology

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/zyvorai/kairon/internal/model"
)

// searchLimit bounds the steps one joint device search may take. Allocate
// runs at most two per node: one over the whole node, and one shared by the
// NUMA node sets it tries.
const searchLimit = 5000

func searchLimitReason() string {
	return fmt.Sprintf("; the joint device search stopped at its limit of %d steps, so an assignment may exist", searchLimit)
}

// searcher looks for an assignment that satisfies every device request at
// once, when filling them one at a time did not. It is a depth-first search
// in a fixed order, so the same input gives the same answer.
type searcher struct {
	steps     int
	exhausted bool
}

func (s *searcher) step() bool {
	if s.steps >= searchLimit {
		s.exhausted = true
		return false
	}
	s.steps++
	return true
}

// group is a set of interchangeable whole devices, or one vGPU parent.
type group struct {
	devices []Device // whole devices, ascending BDF
	parent  *MediatedParent
	numa    int
	// class numbers groups no request can tell apart.
	class int
	index int // in problem.groups

	used   int            // whole devices taken
	picked map[string]int // vGPU instances taken, by type ID
	shared *sharedUse     // set on a function of an SR-IOV GPU

	// free and key describe the current usage; add resets them.
	free map[string]int
	key  string
}

// sharedUse is what the groups on one SR-IOV GPU's functions have taken from
// it together.
type sharedUse struct {
	gpu     *SharedGPU
	picked  map[string]int
	members []*group
}

// maxUnits is the most devices all requests can ask for together.
const maxUnits = 8 * 16

// usageKey describes what g has given, for comparing groups of one class.
func (g *group) usageKey() string {
	if g.key == "" {
		b := strconv.AppendInt(nil, int64(g.class), 10)
		b = append(b, ':')
		b = strconv.AppendInt(b, int64(g.used), 10)
		if g.parent != nil {
			for _, t := range g.parent.Types {
				b = append(b, ',')
				b = strconv.AppendInt(b, int64(g.picked[t.ID]), 10)
			}
		}
		g.key = string(b)
	}
	return g.key
}

// candidate is a group one request can draw from.
type candidate struct {
	group int
	typ   model.TopologyMediatedType // vGPU only
}

type searchReq struct {
	req   model.MachineDevice
	cands []candidate
	// take is how many each candidate gives in the current assignment.
	take []int
}

type problem struct {
	s      *searcher
	groups []*group
	order  []*searchReq
	failed map[string]bool
}

// free is how many more devices or instances candidate c can give, up to
// limit.
func (p *problem) free(c candidate, limit int) int {
	g := p.groups[c.group]
	if g.parent == nil {
		return min(limit, len(g.devices)-g.used)
	}
	if n, ok := g.free[c.typ.ID]; ok {
		return min(limit, n)
	}
	had := g.picked[c.typ.ID]
	var gpu map[string]int
	if g.shared != nil {
		gpu = g.shared.picked
	}
	var n int
	if only(g.picked, c.typ.ID) && only(gpu, c.typ.ID) {
		// Each instance of a type lowers its room by exactly one.
		n = min(maxUnits, g.parent.room(c.typ, g.picked, gpu))
	} else {
		// The most that fits, by bisection: fewer always fit too.
		gpuHad := gpu[c.typ.ID]
		n = sort.Search(maxUnits, func(k int) bool {
			g.picked[c.typ.ID] = had + k + 1
			if !g.parent.fits(g.picked) {
				return true
			}
			if gpu == nil {
				return false
			}
			gpu[c.typ.ID] = gpuHad + k + 1
			return !g.shared.gpu.fits(gpu)
		})
		g.picked[c.typ.ID] = had
		if gpu != nil {
			gpu[c.typ.ID] = gpuHad
		}
	}
	if g.free == nil {
		g.free = map[string]int{}
	}
	g.free[c.typ.ID] = n
	return min(limit, n)
}

// only says whether picked holds nothing but instances of type id.
func only(picked map[string]int, id string) bool {
	for other, n := range picked {
		if n > 0 && other != id {
			return false
		}
	}
	return true
}

func (p *problem) add(c candidate, k int) {
	if k == 0 {
		return
	}
	g := p.groups[c.group]
	g.key = ""
	clear(g.free)
	if g.parent == nil {
		g.used += k
		return
	}
	g.picked[c.typ.ID] += k
	if g.shared != nil {
		g.shared.picked[c.typ.ID] += k
		for _, m := range g.shared.members {
			clear(m.free)
		}
	}
}

// newProblem builds the search for reqs, all rooted ones under root.
func newProblem(s *searcher, g Graph, reqs []model.MachineDevice, allowed map[int]bool, root string) *problem {
	useNUMA := slices.ContainsFunc(reqs, func(r model.MachineDevice) bool { return r.Aligned(model.AlignSameNUMA) })
	p := &problem{s: s, failed: map[string]bool{}}
	for _, r := range reqs {
		p.order = append(p.order, &searchReq{req: r})
	}
	usable := func(r model.MachineDevice, numa int, devRoot string) bool {
		if r.Aligned(model.AlignSamePCIeRoot) && devRoot != root {
			return false
		}
		return !r.Aligned(model.AlignSameNUMA) || numa >= 0
	}
	// The requests a group can serve already say whether it is under root.
	onNUMA := func(class string, numa int) string {
		if useNUMA {
			class += " numa=" + strconv.Itoa(numa)
		}
		return class
	}

	classes, wholeAt := map[string]int{}, map[string]int{}
	shared := map[*SharedGPU]*sharedUse{}
	for _, d := range g.Devices {
		if allowed != nil && !allowed[d.NUMA] {
			continue
		}
		var by []int
		for i, r := range reqs {
			if r.Profile == "" && matches(d, r, minMemoryMiB(r)) && usable(r, d.NUMA, d.root()) {
				by = append(by, i)
			}
		}
		if len(by) == 0 {
			continue
		}
		class := onNUMA(fmt.Sprint(by), d.NUMA)
		at, ok := wholeAt[class]
		if !ok {
			at = len(p.groups)
			wholeAt[class] = at
			classes[class] = len(classes)
			p.groups = append(p.groups, &group{numa: d.NUMA, class: classes[class]})
			for _, i := range by {
				p.order[i].cands = append(p.order[i].cands, candidate{group: at})
			}
		}
		p.groups[at].devices = append(p.groups[at].devices, d)
	}
	for _, mp := range g.Mediated {
		if allowed != nil && !allowed[mp.NUMA] {
			continue
		}
		at := len(p.groups)
		var wants strings.Builder
		for i, r := range reqs {
			t, ok := mediatedType(mp, r)
			if !ok || !usable(r, mp.NUMA, mp.root()) {
				continue
			}
			p.order[i].cands = append(p.order[i].cands, candidate{group: at, typ: t})
			fmt.Fprintf(&wants, " %d=%s", i, t.ID)
		}
		if wants.Len() == 0 {
			continue
		}
		pf := ""
		if mp.GPU != nil {
			pf = mp.GPU.PhysFn
		}
		class := onNUMA(fmt.Sprintf("vgpu%s gpu=%s types=%+v pending=%v/%d", wants.String(), pf, mp.Types, mp.Pending, mp.PendingMiB), mp.NUMA)
		id, ok := classes[class]
		if !ok {
			id = len(classes)
			classes[class] = id
		}
		gr := &group{parent: &mp, numa: mp.NUMA, class: id, picked: map[string]int{}}
		if mp.GPU != nil {
			if shared[mp.GPU] == nil {
				shared[mp.GPU] = &sharedUse{gpu: mp.GPU, picked: map[string]int{}}
			}
			gr.shared = shared[mp.GPU]
			gr.shared.members = append(gr.shared.members, gr)
		}
		gr.index = at
		p.groups = append(p.groups, gr)
	}
	return p
}

// numaNodes lists the NUMA nodes r's candidates are on.
func (p *problem) numaNodes(r *searchReq) []int {
	var out []int
	for _, c := range r.cands {
		if n := p.groups[c.group].numa; !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// supply is how many devices r's candidates (on NUMA node numa, or any when
// numa is -1) can still give, each on its own.
func (p *problem) supply(r *searchReq, numa int) int {
	n := 0
	for _, c := range r.cands {
		if numa < 0 || p.groups[c.group].numa == numa {
			n += p.free(c, r.req.DeviceCount())
		}
	}
	return n
}

// node is where group g sits in the flow: the functions of one SR-IOV GPU are
// one node.
func (p *problem) node(g int) int {
	if s := p.groups[g].shared; s != nil {
		return s.members[0].index
	}
	return g
}

// promising rules out states the requests from i on cannot be filled from:
// each one alone, then all together as a flow of devices from groups to
// requests. The flow ignores that vGPU profiles take different shares of a
// parent or GPU, and which NUMA node a sameNuma request settles on, so it
// never rules out a state that has an assignment.
func (p *problem) promising(i int) bool {
	rest := p.order[i:]
	need := make([]int, len(rest))
	edges := make([][]int, len(rest))
	room := make([]int, len(p.groups))
	total := 0
	for k, r := range rest {
		need[k] = r.req.DeviceCount()
		total += need[k]
		edges[k] = make([]int, len(p.groups))
		var numas []int
		if r.req.Aligned(model.AlignSameNUMA) {
			for _, n := range p.numaNodes(r) {
				if p.supply(r, n) >= need[k] {
					numas = append(numas, n)
				}
			}
			if len(numas) == 0 {
				return false
			}
		}
		for _, c := range r.cands {
			if numas != nil && !slices.Contains(numas, p.groups[c.group].numa) {
				continue
			}
			n := p.free(c, need[k])
			if n == 0 {
				continue
			}
			at := p.node(c.group)
			edges[k][at] = min(need[k], edges[k][at]+n)
			if s := p.groups[c.group].shared; s != nil {
				edges[k][at] = min(edges[k][at], s.gpu.Free(c.typ, s.picked))
			}
		}
		have := 0
		for _, n := range edges[k] {
			have += n
		}
		if have < need[k] {
			return false
		}
	}
	for g, gr := range p.groups {
		if gr.parent == nil {
			room[g] = len(gr.devices) - gr.used
		}
	}
	// A vGPU parent: at most the sum over the profiles asked for. An SR-IOV
	// GPU: also at most that sum over the profiles asked of the GPU.
	counted := map[candidate]bool{}
	onGPU := map[candidate]bool{}
	gpuRoom := map[int]int{}
	for k, r := range rest {
		for _, c := range r.cands {
			at := p.node(c.group)
			if p.groups[c.group].parent == nil || edges[k][at] == 0 {
				continue
			}
			key := candidate{group: c.group, typ: model.TopologyMediatedType{ID: c.typ.ID}}
			if !counted[key] {
				counted[key] = true
				room[at] = min(maxUnits, room[at]+p.free(c, total))
			}
			if s := p.groups[c.group].shared; s != nil {
				key.group = at
				if !onGPU[key] {
					onGPU[key] = true
					gpuRoom[at] += min(total, s.gpu.Free(c.typ, s.picked))
				}
			}
		}
	}
	for at, n := range gpuRoom {
		room[at] = min(room[at], n)
	}
	return maxFlow(need, edges, room) == total
}

// maxFlow is the most units requests can draw from groups: need per request,
// edges[request][group] and room per group, by augmenting paths.
func maxFlow(need []int, edges [][]int, room []int) int {
	f := flow{edges: edges, room: room, given: make([][]int, len(need)), filled: make([]int, len(room)), seen: make([]bool, len(room))}
	for k := range f.given {
		f.given[k] = make([]int, len(room))
	}
	total := 0
	for k := range need {
		for range need[k] {
			clear(f.seen)
			if !f.augment(k) {
				break
			}
			total++
		}
	}
	return total
}

type flow struct {
	edges, given [][]int
	room, filled []int
	seen         []bool
}

// augment gives request r one more unit, moving others' units if needed.
func (f *flow) augment(r int) bool {
	for g := range f.room {
		if f.seen[g] || f.given[r][g] >= f.edges[r][g] {
			continue
		}
		f.seen[g] = true
		if f.filled[g] < f.room[g] {
			f.filled[g]++
			f.given[r][g]++
			return true
		}
		for o := range f.given {
			if f.given[o][g] > 0 && f.augment(o) {
				f.given[o][g]--
				f.given[r][g]++
				return true
			}
		}
	}
	return false
}

// state is what the groups have given so far; groups of one class are
// interchangeable, so only their sorted usage matters.
func (p *problem) state(i int) string {
	parts := make([]string, len(p.groups))
	for g, gr := range p.groups {
		parts[g] = gr.usageKey()
	}
	slices.Sort(parts)
	return strconv.Itoa(i) + "|" + strings.Join(parts, "|")
}

// solve assigns the requests from i on.
func (p *problem) solve(i int) bool {
	if i == len(p.order) {
		return true
	}
	if !p.s.step() {
		return false
	}
	key := p.state(i)
	if p.failed[key] {
		return false
	}
	r := p.order[i]
	numas := []int{-1}
	if r.req.Aligned(model.AlignSameNUMA) {
		numas = p.numaNodes(r)
	}
	for _, numa := range numas {
		if p.distribute(i, numa) {
			return true
		}
		if p.s.exhausted {
			return false
		}
	}
	p.failed[key] = true
	return false
}

// distribute tries every way of drawing request i's devices from its
// candidates, as many as possible from the earliest first.
func (p *problem) distribute(i, numa int) bool {
	r := p.order[i]
	caps := make([]int, len(r.cands))
	before := make([]string, len(r.cands))
	after := make([]int, len(r.cands)+1)
	for c := len(r.cands) - 1; c >= 0; c-- {
		g := p.groups[r.cands[c].group]
		if numa < 0 || g.numa == numa {
			caps[c] = p.free(r.cands[c], r.req.DeviceCount())
		}
		after[c] = after[c+1] + caps[c]
		before[c] = g.usageKey()
	}
	r.take = make([]int, len(r.cands))
	var rec func(c, need int) bool
	rec = func(c, need int) bool {
		if need == 0 {
			clear(r.take[c:])
			return p.promising(i+1) && p.solve(i+1)
		}
		if after[c] < need {
			return false
		}
		most := min(need, caps[c])
		if p.groups[r.cands[c].group].shared != nil {
			// Its siblings may have taken from the GPU since caps.
			most = min(most, p.free(r.cands[c], need))
		}
		// Of two vGPU parents that are alike so far, the earlier one
		// gives at least as much: the other way round is the same.
		if p.groups[r.cands[c].group].parent != nil {
			for o := c - 1; o >= 0; o-- {
				if before[o] == before[c] {
					most = min(most, r.take[o])
					break
				}
			}
		}
		for k := most; k >= 0; k-- {
			if !p.s.step() {
				return false
			}
			r.take[c] = k
			p.add(r.cands[c], k)
			if rec(c+1, need-k) {
				return true
			}
			p.add(r.cands[c], -k)
			if p.s.exhausted {
				break
			}
		}
		r.take[c] = 0
		return false
	}
	return rec(0, r.req.DeviceCount())
}

// search finds devices for every request at once. reqs is in the order
// pickDevices fills and reports them: samePcieRoot requests first.
func (s *searcher) search(g Graph, reqs []model.MachineDevice, allowed map[int]bool) ([]model.AllocatedDevice, bool) {
	rooted := slices.ContainsFunc(reqs, func(r model.MachineDevice) bool { return r.Aligned(model.AlignSamePCIeRoot) })
	for _, v := range familyVariants(g, reqs) {
		roots := []string{""}
		if rooted {
			roots = rootNames(v)
		}
		for _, root := range roots {
			p := newProblem(s, v, reqs, allowed, root)
			asked := slices.Clone(p.order)
			// The request with the fewest spare candidates first.
			spare := map[*searchReq]int{}
			for _, r := range p.order {
				spare[r] = p.supply(r, -1) - r.req.DeviceCount()
			}
			slices.SortStableFunc(p.order, func(a, b *searchReq) int { return spare[a] - spare[b] })
			if p.promising(0) && p.solve(0) {
				return p.allocated(asked), true
			}
			if s.exhausted {
				return nil, false
			}
		}
	}
	return nil, false
}

// allocated turns the solved problem into devices, request by request as
// asked, taking the lowest addresses of each group first.
func (p *problem) allocated(asked []*searchReq) []model.AllocatedDevice {
	next := make([]int, len(p.groups))
	var out []model.AllocatedDevice
	for _, r := range asked {
		var whole []Device
		for c, k := range r.take {
			if k == 0 {
				continue
			}
			g := p.groups[r.cands[c].group]
			if g.parent == nil {
				whole = append(whole, g.devices[next[r.cands[c].group]:][:k]...)
				next[r.cands[c].group] += k
				continue
			}
			for range k {
				out = append(out, mediatedDevice(r.req.Name, *g.parent, r.cands[c].typ))
			}
		}
		sort.Slice(whole, func(i, j int) bool { return whole[i].BDF < whole[j].BDF })
		for _, d := range whole {
			out = append(out, wholeDevice(r.req.Name, d))
		}
	}
	return out
}
