package live8111

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/wttac/wt-tac/internal/model"
)

const (
	threatAirRangeKm  = 40.0 // announce enemy aircraft inside this range
	threatSamRangeKm  = 30.0 // announce newly seen SAMs inside this range
	threatConfirmHits = 4    // samples before a contact counts (~1 s)
	threatGroupDelay  = 1500 * time.Millisecond
	threatKillDelay   = 2 * time.Second  // several kills at once become one alert
	threatAirLost     = 25 * time.Second // off the map this long = contact lost
	threatAirForget   = 90 * time.Second
	threatMatchGap    = 60 * time.Second // no map objects this long = new match
	threatSamQuiet    = 5 * time.Minute  // silence before a long-range SAM is "active" again
	threatStaleSec    = 15               // ignore kill feed lines older than this (history on join)
	threatSamSameKm   = 2.5
	threatGroupKm     = 6.0              // bandits this close together are one group
	threatCallGap     = 10 * time.Second // collect newcomers this long between calls
	threatUrgentKm    = 15.0             // a hot bandit inside this does not wait
	threatUrgentGap   = 4 * time.Second
	threatHotDeg      = 45.0  // nose within this of us = hot
	threatColdDeg     = 135.0 // nose this far off us = cold
)

type threatContact struct {
	x, z      float64
	seen      time.Time
	hits      int
	dx, dz    float64 // nose direction on the map, 0,0 = not sent
	announced bool
	lost      bool
}

// ThreatTracker turns live map snapshots into alerts, only when a threat appears or goes away.
//
// Ground SAMs blink on and off the map for minutes at a time, so a vanished SAM is never reported
// as gone. Only the kill feed confirms that a long-range SAM or radar was destroyed.
// It is not safe for concurrent use: call Update from the poller callback only.
type ThreatTracker struct {
	air, sams          []*threatContact
	airSince, samSince time.Time // when the oldest unspoken contact became ready
	airCall, samCall   time.Time // last time we spoke about new contacts
	lostCall           time.Time
	started            time.Time
	lastObjects        time.Time
	lastPlayer         time.Time
	mapMin, mapSpan    float64
	lastSamShot        map[string]time.Time
	kills              map[string]int
	killsSince         time.Time
	lastEventID        int
	feedSeen           bool
	nextID             int64
}

func NewThreatTracker() *ThreatTracker {
	return &ThreatTracker{lastSamShot: map[string]time.Time{}, kills: map[string]int{}}
}

func (t *ThreatTracker) reset(now time.Time) {
	t.air, t.sams = nil, nil
	t.airSince, t.samSince, t.airCall, t.samCall, t.lostCall = time.Time{}, time.Time{}, time.Time{}, time.Time{}, time.Time{}
	t.lastPlayer = time.Time{}
	t.started = now
	t.lastSamShot = map[string]time.Time{}
}

// Update consumes one snapshot and returns the alerts it triggers (usually none).
func (t *ThreatTracker) Update(st model.LiveState, now time.Time) []model.ThreatAlert {
	out := t.readKillFeed(st, now, nil)
	if !st.InMatch || len(st.Objects) == 0 {
		return out
	}
	if t.lastObjects.IsZero() || now.Sub(t.lastObjects) > threatMatchGap || st.MapMinKm != t.mapMin || st.MapSpanKm != t.mapSpan {
		t.reset(now)
		t.mapMin, t.mapSpan = st.MapMinKm, st.MapSpanKm
	}
	t.lastObjects = now

	var me *model.LiveObj
	var airNow, samNow []model.LiveObj
	for i := range st.Objects {
		o := &st.Objects[i]
		switch {
		case o.Category == "player":
			me = o
		case o.Side != "enemy":
		case o.Category == "aa":
			samNow = append(samNow, *o)
		case o.Category == "air_fighter" || o.Category == "air_attacker" || o.Category == "air_bomber" || o.Category == "air_heli":
			airNow = append(airNow, *o)
		}
	}
	if me == nil {
		return out // dead or in a menu: ranges mean nothing, hold everything
	}
	if !t.lastPlayer.IsZero() && now.Sub(t.lastPlayer) > 5*time.Second {
		// Just respawned: contacts were not observable, so do not call them lost.
		for _, c := range t.air {
			c.seen = c.seen.Add(now.Sub(t.lastPlayer))
		}
	}
	t.lastPlayer = now
	t.trackAir(airNow, now)
	kept := t.air[:0]
	for _, c := range t.air {
		if now.Sub(c.seen) < threatAirForget {
			kept = append(kept, c)
		}
	}
	t.air = kept
	for _, o := range samNow {
		c := nearestContact(t.sams, o.XKm, o.ZKm, threatSamSameKm)
		if c == nil {
			// SAMs already on the map when we join are known, not news.
			c = &threatContact{announced: now.Sub(t.started) < 5*time.Second}
			t.sams = append(t.sams, c)
		}
		c.x, c.z, c.seen = o.XKm, o.ZKm, now
		c.hits++
	}

	bandits := unspoken(t.air, me, threatAirRangeKm, now)
	urgent := false
	for _, c := range bandits {
		urgent = urgent || (c.rangeTo(me) <= threatUrgentKm && c.aspect(me.XKm, me.ZKm) == "hot")
	}
	if due(&t.airSince, t.airCall, len(bandits) > 0, urgent, now) {
		out = append(out, t.airAlert(bandits, me, now))
		t.airCall, t.airSince = now, time.Time{}
	}
	sams := unspoken(t.sams, me, threatSamRangeKm, now)
	if due(&t.samSince, t.samCall, len(sams) > 0, false, now) {
		out = append(out, t.samAlert(sams, me, now))
		t.samCall, t.samSince = now, time.Time{}
	}
	if now.Sub(t.lostCall) >= threatCallGap {
		if a, ok := t.lostAlert(now); ok {
			out = append(out, a)
			t.lostCall = now
		}
	}
	return out
}

// unspoken returns contacts that are confirmed, in range, on the map now and not yet announced.
func unspoken(list []*threatContact, me *model.LiveObj, maxKm float64, now time.Time) []*threatContact {
	var out []*threatContact
	for _, c := range list {
		if !c.announced && c.hits >= threatConfirmHits && now.Sub(c.seen) <= time.Second && c.rangeTo(me) <= maxKm {
			out = append(out, c)
		}
	}
	return out
}

// due decides when to speak. The first contact after a quiet spell is called almost at once.
// After that, newcomers are collected into one call, unless one is an immediate danger.
func due(since *time.Time, lastCall time.Time, waiting, urgent bool, now time.Time) bool {
	if !waiting {
		*since = time.Time{}
		return false
	}
	if since.IsZero() {
		*since = now
	}
	gap := threatCallGap
	if urgent {
		gap = threatUrgentGap
	}
	return now.Sub(*since) >= threatGroupDelay && now.Sub(lastCall) >= gap
}

// airAlert calls a lone bandit individually and bandits flying together as one group with a count.
// The nearest group comes first, at most two are described, and the rest are only counted.
func (t *ThreatTracker) airAlert(list []*threatContact, me *model.LiveObj, now time.Time) model.ThreatAlert {
	kind, single, group := "air_new", "New bandit", "New group of %d"
	back := true
	for _, c := range list {
		back = back && c.lost
	}
	if back {
		kind, single, group = "air_back", "Bandit back", "%d bandits back"
	}
	for _, c := range list {
		c.announced, c.lost = true, false
	}
	groups := groupContacts(list, me)
	a := t.alert(kind, "", 0, now)
	a.Count = len(list)
	rest := 0
	for i, g := range groups {
		if i >= 2 {
			rest += len(g)
			continue
		}
		brg, km := g[0].bearingFrom(me), g[0].roundedKm(me)
		aspect := groupAspect(g, me)
		name := single
		switch {
		case len(g) > 1 && i == 0:
			name = fmt.Sprintf(group, len(g))
		case len(g) > 1:
			name = fmt.Sprintf("Group of %d", len(g))
		case i > 0:
			name = "Single"
		}
		text := fmt.Sprintf("%s, bearing %03d, %d kilometers", name, brg, km)
		if aspect != "" {
			text += ", " + aspect
		}
		if i == 0 {
			a.Text, a.BearingDeg, a.RangeKm, a.Aspect = text+".", brg, km, aspect
		} else {
			a.Text += " " + text + "."
		}
	}
	if rest > 0 {
		a.Text += fmt.Sprintf(" %d more.", rest)
	}
	return a
}

func (t *ThreatTracker) samAlert(list []*threatContact, me *model.LiveObj, now time.Time) model.ThreatAlert {
	near := list[0]
	for _, c := range list {
		c.announced = true
		if c.rangeTo(me) < near.rangeTo(me) {
			near = c
		}
	}
	brg, km := near.bearingFrom(me), near.roundedKm(me)
	text := fmt.Sprintf("New SAM, bearing %03d, %d kilometers.", brg, km)
	if len(list) > 1 {
		text = fmt.Sprintf("%d new SAMs, nearest bearing %03d, %d kilometers.", len(list), brg, km)
	}
	a := t.alert("sam_new", text, 1, now)
	a.BearingDeg, a.RangeKm, a.Count = brg, km, len(list)
	return a
}

func (t *ThreatTracker) lostAlert(now time.Time) (model.ThreatAlert, bool) {
	gone, left := 0, 0
	for _, c := range t.air {
		switch {
		case !c.announced:
		case now.Sub(c.seen) > threatAirLost:
			c.announced, c.lost = false, true
			gone++
		default:
			left++
		}
	}
	if gone == 0 {
		return model.ThreatAlert{}, false
	}
	text := "Bandit lost."
	if gone > 1 {
		text = fmt.Sprintf("%d bandits lost.", gone)
	}
	if left > 0 {
		text += fmt.Sprintf(" %d left.", left)
	} else {
		text += " No bandits nearby."
	}
	a := t.alert("air_lost", text, 2, now)
	a.Count = gone
	return a, true
}

// groupContacts joins contacts within threatGroupKm of each other. Groups and their members are
// sorted nearest first.
func groupContacts(list []*threatContact, me *model.LiveObj) [][]*threatContact {
	left := append([]*threatContact(nil), list...)
	sort.Slice(left, func(i, j int) bool { return left[i].rangeTo(me) < left[j].rangeTo(me) })
	var groups [][]*threatContact
	for len(left) > 0 {
		g := []*threatContact{left[0]}
		left = left[1:]
		for i := 0; i < len(g); i++ {
			var apart []*threatContact
			for _, c := range left {
				if math.Hypot(c.x-g[i].x, c.z-g[i].z) <= threatGroupKm {
					g = append(g, c)
				} else {
					apart = append(apart, c)
				}
			}
			left = apart
		}
		sort.Slice(g, func(i, j int) bool { return g[i].rangeTo(me) < g[j].rangeTo(me) })
		groups = append(groups, g)
	}
	return groups
}

// groupAspect is the shared aspect, or how many are hot when the group is mixed.
func groupAspect(g []*threatContact, me *model.LiveObj) string {
	first, same, hot := g[0].aspect(me.XKm, me.ZKm), true, 0
	for _, c := range g {
		a := c.aspect(me.XKm, me.ZKm)
		same = same && a == first
		if a == "hot" {
			hot++
		}
	}
	if same {
		return first
	}
	if hot > 0 {
		return fmt.Sprintf("%d hot", hot)
	}
	return "crossing"
}

func (c *threatContact) rangeTo(me *model.LiveObj) float64 {
	return math.Hypot(c.x-me.XKm, c.z-me.ZKm)
}

func (c *threatContact) roundedKm(me *model.LiveObj) int {
	return int(math.Max(1, math.Round(c.rangeTo(me))))
}

func (c *threatContact) bearingFrom(me *model.LiveObj) int {
	return int(math.Round(math.Atan2(c.x-me.XKm, c.z-me.ZKm)*180/math.Pi)+360) % 360
}

func (t *ThreatTracker) alert(kind, text string, priority int, now time.Time) model.ThreatAlert {
	t.nextID++
	return model.ThreatAlert{ID: t.nextID, Kind: kind, Text: text, Priority: priority, TsMs: now.UnixMilli()}
}

// trackAir pairs current blips with known contacts, nearest first. The map gives aircraft no IDs.
func (t *ThreatTracker) trackAir(blips []model.LiveObj, now time.Time) {
	type pair struct {
		d    float64
		i, j int
	}
	var pairs []pair
	for i, o := range blips {
		for j, c := range t.air {
			d := math.Hypot(o.XKm-c.x, o.ZKm-c.z)
			if d < 1+0.6*now.Sub(c.seen).Seconds() {
				pairs = append(pairs, pair{d, i, j})
			}
		}
	}
	sort.Slice(pairs, func(a, b int) bool { return pairs[a].d < pairs[b].d })
	usedBlip, usedContact := map[int]bool{}, map[int]bool{}
	for _, p := range pairs {
		if usedBlip[p.i] || usedContact[p.j] {
			continue
		}
		usedBlip[p.i], usedContact[p.j] = true, true
		c := t.air[p.j]
		c.x, c.z, c.seen = blips[p.i].XKm, blips[p.i].ZKm, now
		c.dx, c.dz = blips[p.i].Dx, -blips[p.i].Dy
		c.hits++
	}
	for i, o := range blips {
		if !usedBlip[i] {
			t.air = append(t.air, &threatContact{x: o.XKm, z: o.ZKm, dx: o.Dx, dz: -o.Dy, seen: now, hits: 1})
		}
	}
}

// aspect says whether the contact points at us ("hot"), away ("cold") or neither ("crossing").
// It is empty when the map sends no direction, as for SAMs.
func (c *threatContact) aspect(meX, meZ float64) string {
	toX, toZ := meX-c.x, meZ-c.z
	size := math.Hypot(c.dx, c.dz) * math.Hypot(toX, toZ)
	if size == 0 {
		return ""
	}
	off := math.Acos(math.Max(-1, math.Min(1, (c.dx*toX+c.dz*toZ)/size))) * 180 / math.Pi
	switch {
	case off <= threatHotDeg:
		return "hot"
	case off >= threatColdDeg:
		return "cold"
	}
	return "crossing"
}

func nearestContact(list []*threatContact, x, z, maxKm float64) *threatContact {
	var best *threatContact
	for _, c := range list {
		if d := math.Hypot(c.x-x, c.z-z); d < maxKm {
			best, maxKm = c, d
		}
	}
	return best
}

func longRangeSamTeam(system string) (team int, ok bool) {
	for _, s := range knownSamSystems {
		if s.Canonical == system {
			return s.Team, s.IsLong
		}
	}
	return 0, false
}

func (t *ThreatTracker) readKillFeed(st model.LiveState, now time.Time, out []model.ThreatAlert) []model.ThreatAlert {
	if len(t.kills) > 0 && now.Sub(t.killsSince) >= threatKillDelay {
		names := make([]string, 0, len(t.kills))
		for name := range t.kills {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			text := name + " destroyed."
			if n := t.kills[name]; n > 1 {
				text = fmt.Sprintf("%d %ss destroyed.", n, name)
			}
			out = append(out, t.alert("sam_destroyed", text, 1, now))
		}
		t.kills = map[string]int{}
	}

	newest := 0
	if len(st.HudFeed) > 0 {
		newest = st.HudFeed[0].ID // newest first
	}
	if !t.feedSeen {
		t.feedSeen, t.lastEventID = true, newest // what happened before we started is not news
		return out
	}
	if newest == 0 {
		return out
	}
	if newest < t.lastEventID {
		t.lastEventID = 0 // the game restarted its message counter
	}
	for i := len(st.HudFeed) - 1; i >= 0; i-- {
		ev := st.HudFeed[i]
		if ev.ID <= t.lastEventID || st.HudClockSec-ev.TimeSec > threatStaleSec || st.DetectedMyTeam == 0 {
			continue
		}
		switch ev.Kind {
		case "sam_destroyed":
			if team, long := longRangeSamTeam(ev.System); long && team != st.DetectedMyTeam {
				t.addKill(ev.System+" "+ev.Component, now)
			}
		case "aew_destroyed":
			if team, _, ok := matchAewTarget(ev.Target); ok && team != 0 && team != st.DetectedMyTeam {
				t.addKill(strings.TrimPrefix(ev.System, "55Zh6 ")+" radar", now)
			}
		case "sam_kill_air", "sam_intercept":
			if team, long := longRangeSamTeam(ev.System); long && team != st.DetectedMyTeam {
				if last, ok := t.lastSamShot[ev.System]; !ok || now.Sub(last) > threatSamQuiet {
					out = append(out, t.alert("sam_active", "Warning, "+ev.System+" is active.", 1, now))
				}
				t.lastSamShot[ev.System] = now
			}
		}
	}
	t.lastEventID = newest
	return out
}

func (t *ThreatTracker) addKill(name string, now time.Time) {
	if len(t.kills) == 0 {
		t.killsSince = now
	}
	t.kills[name]++
}
