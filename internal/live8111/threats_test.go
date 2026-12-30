package live8111

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/wttac/wt-tac/internal/model"
)

// threatSim feeds snapshots 250 ms apart, like the real poller.
type threatSim struct {
	tr  *ThreatTracker
	now time.Time
	st  model.LiveState
	got []string
}

func newThreatSim() *threatSim {
	return &threatSim{tr: NewThreatTracker(), now: time.Unix(1_700_000_000, 0),
		st: model.LiveState{InMatch: true, MapSpanKm: 131, DetectedMyTeam: 2, HudClockSec: 100}}
}

func (s *threatSim) run(d time.Duration, objs ...model.LiveObj) {
	s.st.Objects = objs
	for end := s.now.Add(d); s.now.Before(end); s.now = s.now.Add(250 * time.Millisecond) {
		for _, a := range s.tr.Update(s.st, s.now) {
			s.got = append(s.got, a.Text)
		}
	}
}

func (s *threatSim) feed(id int, line string) {
	parsed, ok := ParseHudDamageLine(line)
	if !ok {
		panic("not a feed line: " + line)
	}
	ev := model.LiveHudEvent{ID: id, TimeSec: s.st.HudClockSec, Kind: parsed.Kind, Component: parsed.Component, Target: parsed.Target, System: parsed.Sam.Canonical}
	s.st.HudFeed = append([]model.LiveHudEvent{ev}, s.st.HudFeed...)
}

func (s *threatSim) expect(t *testing.T, want ...string) {
	t.Helper()
	if strings.Join(s.got, "|") != strings.Join(want, "|") {
		t.Fatalf("alerts:\n got %q\nwant %q", s.got, want)
	}
	s.got = nil
}

func obj(cat, side string, x, z float64) model.LiveObj {
	return model.LiveObj{Category: cat, Side: side, XKm: x, ZKm: z}
}

var threatMe = obj("player", "player", 0, 0)

func TestThreatAircraftAppearLostAndBack(t *testing.T) {
	s := newThreatSim()
	s.run(10*time.Second, threatMe, obj("air_fighter", "friendly", 5, 5))
	s.expect(t)
	s.run(30*time.Second, threatMe, obj("air_fighter", "enemy", -20, -20))
	s.expect(t, "New bandit, bearing 225, 28 kilometers.") // once, not on every sample
	s.run(20*time.Second, threatMe)
	s.expect(t) // a short dropout is not "lost"
	s.run(5*time.Second, threatMe, obj("air_fighter", "enemy", -20, -20))
	s.expect(t)
	s.run(30*time.Second, threatMe)
	s.expect(t, "Bandit lost. No bandits nearby.")
	s.run(5*time.Second, threatMe, obj("air_fighter", "enemy", -20, -20))
	s.expect(t, "Bandit back, bearing 225, 28 kilometers.")
}

func TestThreatAircraftRangeGroupingAndRespawn(t *testing.T) {
	s := newThreatSim()
	s.run(10*time.Second, threatMe, obj("air_fighter", "enemy", 0, 60))
	s.expect(t) // too far away
	s.run(5*time.Second, threatMe, obj("air_fighter", "enemy", 0, 30), obj("air_bomber", "enemy", 20, 0))
	s.expect(t, "New bandit, bearing 090, 20 kilometers. Single, bearing 000, 30 kilometers.")
	s.run(50*time.Second, obj("aa", "friendly", 1, 1)) // dead: no player on the map
	s.run(5*time.Second, threatMe, obj("air_fighter", "enemy", 0, 30), obj("air_bomber", "enemy", 20, 0))
	s.expect(t)
	s.run(27*time.Second, threatMe, obj("air_bomber", "enemy", 20, 0))
	s.expect(t, "Bandit lost. 1 left.")
}

func TestThreatSamAnnouncedOnceAndNeverReportedGone(t *testing.T) {
	s := newThreatSim()
	s.run(10*time.Second, threatMe, obj("aa", "enemy", 0, 10))
	s.expect(t) // already there when we joined
	s.run(10*time.Second, threatMe, obj("aa", "enemy", 0, 10), obj("aa", "enemy", 25, 0), obj("aa", "enemy", 0, -50))
	s.expect(t, "New SAM, bearing 090, 25 kilometers.")
	s.run(5*time.Minute, threatMe) // SAMs blink off the map for minutes
	s.run(10*time.Second, threatMe, obj("aa", "enemy", 25, 0))
	s.expect(t)
}

func TestThreatKillFeed(t *testing.T) {
	s := newThreatSim()
	s.feed(10, `X (F-15EX) destroyed "S-300" radar`) // happened before we started
	s.run(5*time.Second, threatMe)
	s.expect(t)
	s.feed(11, `"S-300" radar shot down Y (F-15EX)`)
	s.run(2*time.Second, threatMe)
	s.feed(12, `"S-300" radar shot down Z (F-15EX)`)
	s.run(2*time.Second, threatMe)
	s.expect(t, "Warning, S-300 is active.")
	s.feed(13, `X (F-15EX) destroyed "S-300" launcher`)
	s.feed(14, `X (F-15EX) destroyed "S-300" launcher`)
	s.feed(15, `X (F-15EX) destroyed "S-300" radar`)
	s.feed(16, `Q (Su-34) destroyed FSAF SAMP/T (TEL)`) // our own side's SAM
	s.feed(17, `T-80BVM destroyed 2S6`)                 // short range: too many to be news
	s.feed(18, `X (F-15EX) destroyed "Nebo" radar`)
	s.run(5*time.Second, threatMe)
	s.expect(t, "Nebo radar destroyed.", "2 S-300 launchers destroyed.", "S-300 radar destroyed.")
	s.st.HudFeed, s.st.DetectedMyTeam = nil, 1 // next game: counter restarts, other team
	s.feed(1, `Q (Su-34) destroyed FSAF SAMP/T (TEL)`)
	s.run(5*time.Second, threatMe)
	s.expect(t, "SAMP/T launcher destroyed.")
}

func TestThreatOldFeedHistoryIsSilent(t *testing.T) {
	s := newThreatSim()
	s.run(time.Second, threatMe)
	s.feed(1, `X (F-15EX) destroyed "S-300" radar`)
	s.st.HudClockSec += 600 // joined late: the game sends the whole history at once
	s.run(5*time.Second, threatMe)
	s.expect(t)
}

func TestThreatNewMapStartsFresh(t *testing.T) {
	s := newThreatSim()
	s.run(10*time.Second, threatMe)
	s.run(5*time.Second, threatMe, obj("aa", "enemy", 0, 10), obj("air_fighter", "enemy", 10, 0))
	s.expect(t, "New bandit, bearing 090, 10 kilometers.", "New SAM, bearing 000, 10 kilometers.")
	s.st.MapSpanKm = 262 // next match, different map
	s.run(10*time.Second, threatMe, obj("aa", "enemy", 0, 20))
	s.expect(t) // no "Bandit lost" for the old match, and its SAMs count as already known
	s.run(5*time.Second, threatMe, obj("aa", "enemy", 0, 20), obj("aa", "enemy", 0, -9), obj("aa", "enemy", -20, 0))
	s.expect(t, "2 new SAMs, nearest bearing 180, 9 kilometers.")
}

func TestThreatSeveralLostAtOnceAndHangar(t *testing.T) {
	s := newThreatSim()
	s.run(5*time.Second, threatMe, obj("air_fighter", "enemy", 0, 30), obj("air_heli", "enemy", 20, 0))
	s.expect(t, "New bandit, bearing 090, 20 kilometers. Single, bearing 000, 30 kilometers.")
	s.run(30*time.Second, threatMe)
	s.expect(t, "2 bandits lost. No bandits nearby.")
	s.st.InMatch = false
	s.run(5*time.Second, threatMe, obj("air_fighter", "enemy", 0, 5))
	s.expect(t)
}

func TestThreatUnknownTeamStaysSilentOnKills(t *testing.T) {
	s := newThreatSim()
	s.st.DetectedMyTeam = 0 // cannot tell whose SAM it was
	s.run(time.Second, threatMe)
	s.feed(1, `X (F-15EX) destroyed "S-300" radar`)
	s.run(5*time.Second, threatMe)
	s.expect(t)
}

func TestThreatHotColdCrossing(t *testing.T) {
	// Bandit due south of us. The map's dy points down (south), so dy=-1 is flying north, at us.
	for _, c := range []struct {
		dx, dy float64
		want   string
	}{
		{0, -1, ", hot."}, {0.6, -0.8, ", hot."}, {0, 1, ", cold."}, {-0.6, 0.8, ", cold."},
		{1, 0, ", crossing."}, {-0.8, -0.6, ", crossing."}, {0, 0, "."},
	} {
		s := newThreatSim()
		o := obj("air_fighter", "enemy", 0, -20)
		o.Dx, o.Dy = c.dx, c.dy
		s.run(5*time.Second, threatMe, o)
		s.expect(t, "New bandit, bearing 180, 20 kilometers"+c.want)
	}

	// It is where the nose points when we speak, and the nearest comes first.
	s := newThreatSim()
	near, far := obj("air_fighter", "enemy", 10, 0), obj("air_fighter", "enemy", 0, 30)
	near.Dx, far.Dx = -1, -1
	s.run(500*time.Millisecond, threatMe, near, far)
	near.Dx = 1
	s.run(5*time.Second, threatMe, near, far)
	s.expect(t, "New bandit, bearing 090, 10 kilometers, cold. Single, bearing 000, 30 kilometers, crossing.")
}

func TestThreatGroupsAndSingles(t *testing.T) {
	at := func(x, z, dx, dy float64) model.LiveObj {
		o := obj("air_fighter", "enemy", x, z)
		o.Dx, o.Dy = dx, dy
		return o
	}
	s := newThreatSim()
	s.run(5*time.Second, threatMe, at(0, 30, 0, 1), at(3, 32, 0, 1), at(6, 34, 0, 1))
	s.expect(t, "New group of 3, bearing 000, 30 kilometers, hot.")

	s = newThreatSim()
	s.run(5*time.Second, threatMe, at(0, 20, 0, 1), at(3, 20, 0, -1), at(-30, 0, -1, 0), at(0, -35, 1, 0), at(2, -36, 1, 0))
	s.expect(t, "New group of 2, bearing 000, 20 kilometers, 1 hot. Single, bearing 270, 30 kilometers, cold. 2 more.")
}

func TestThreatWaveIsCollectedIntoOneCall(t *testing.T) {
	s := newThreatSim()
	objs := []model.LiveObj{threatMe}
	for i := 0; i < 6; i++ { // one more bandit every 1.5 s, none of them close
		objs = append(objs, obj("air_fighter", "enemy", float64(i)*2, 30))
		s.run(1500*time.Millisecond, objs...)
	}
	s.run(15*time.Second, objs...)
	s.expect(t, "New group of 2, bearing 000, 30 kilometers.", "New group of 4, bearing 008, 30 kilometers.")
	s.run(30*time.Second, threatMe)
	s.expect(t, "6 bandits lost. No bandits nearby.")
	s.run(5*time.Second, objs[0], objs[1], objs[2])
	s.expect(t, "2 bandits back, bearing 000, 30 kilometers.")
}

func TestThreatCloseHotBanditDoesNotWait(t *testing.T) {
	far := obj("air_fighter", "enemy", 0, 30)
	danger := obj("air_fighter", "enemy", 12, 0)
	calm := danger
	danger.Dx, calm.Dx = -1, 1 // nose at us, nose away
	for _, c := range []struct {
		o    model.LiveObj
		want int // calls within 6 s of the first one
	}{{danger, 2}, {calm, 1}} {
		s := newThreatSim()
		s.run(3*time.Second, threatMe, far)
		s.run(5*time.Second, threatMe, far, c.o)
		if len(s.got) != c.want {
			t.Fatalf("dx=%v: got %q, want %d calls", c.o.Dx, s.got, c.want)
		}
	}
}

// Plays a recorded session folder through the poller:
//
//	WT_TAC_RECORDING=<cache>/live8111_logs/sessions/<id> go test ./internal/live8111 -run TestThreatRecording -v
func TestThreatRecording(t *testing.T) {
	dir := os.Getenv("WT_TAC_RECORDING")
	if dir == "" {
		t.Skip("set WT_TAC_RECORDING to a recorded session folder")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "seg_*.jsonl"))
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("no recording in " + dir)
	}
	p, tr := NewPoller("http://127.0.0.1:1"), NewThreatTracker()
	var first, last time.Time
	count := 0
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(nil, 16<<20)
		for sc.Scan() {
			var rec RawPollRecord
			if json.Unmarshal(sc.Bytes(), &rec) != nil || rec.TsMs == 0 {
				continue
			}
			p.replayRawRecord(rec)
			st := p.Snapshot()
			st.DetectedMyTeam = rec.MyTeam // no map matcher in this test
			last = time.UnixMilli(rec.TsMs)
			if first.IsZero() {
				first = last
			}
			for _, a := range tr.Update(st, last) {
				count++
				t.Logf("%6s  %-13s %s", last.Sub(first).Truncate(time.Second), a.Kind, a.Text)
			}
		}
		f.Close()
	}
	t.Logf("TOTAL %d alerts in %.0f minutes", count, last.Sub(first).Minutes())
}
