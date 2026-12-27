package server

import (
	"errors"
	"fmt"
	"testing"
)

func TestReproLongMemoryDuplicatePromotionAndTimeDrift(t *testing.T) {
	at := int64(1_700_000_000_000)
	recent, _ := ApplyMemory(nil, TurnInput{TurnID: "t1", Kind: KindManual, AtMS: at, HasImage: true,
		Focus: &Focus{Key: "cup", Detail: "白杯", Confidence: 0.95}, ActualLine: "白杯在桌上"})
	long, recent := legacyPromotionEvents(recent, longMemoryLimit("u1"))
	if len(long) != 1 || recent[0].ID != long[0].ID || !recent[0].LongTerm {
		t.Fatalf("recent state must share promoted ID: recent=%+v long=%+v", recent, long)
	}
	firstID, firstTime, firstCount := long[0].ID, long[0].LastAtMS, long[0].Count
	for i := 2; i <= 6; i++ {
		recent, _ = ApplyMemory(recent, TurnInput{TurnID: fmt.Sprintf("t%d", i), Kind: KindAuto, AtMS: at + int64(i)*1000})
		long = AdmitEvents(long, BuildMemoryEvents(TurnInput{TurnID: fmt.Sprintf("t%d", i), Kind: KindAuto, AtMS: at + int64(i)*1000}, recent, longToMemories(long), map[string]bool{}, at+int64(i)*1000), longMemoryLimit("u1"), at+int64(i)*1000)
		if len(long) != 1 || long[0].ID != firstID || long[0].Count != firstCount || long[0].LastAtMS != firstTime {
			t.Fatalf("turn %d duplicated or drifted: %+v", i, long)
		}
	}
}

func TestReproTransientCommandsNotPromoted(t *testing.T) {
	at := int64(1_700_000_000_000)
	for _, text := range []string{"给我讲个故事", "锐评一下", "你好", "在吗", "然后呢", "安静点", "今天有点累"} {
		recent, _ := ApplyMemory(nil, TurnInput{TurnID: "t1", Kind: KindText, AtMS: at, UserText: text, ActualLine: "嗯"})
		long, _ := legacyPromotionEvents(recent, longMemoryLimit("u1"))
		if len(long) != 0 {
			t.Fatalf("transient text %q was promoted: %+v", text, long)
		}
	}
}

func TestReproAdmissionAndNeutralVisualDetail(t *testing.T) {
	at := int64(1_700_000_000_000)
	recent, _ := ApplyMemory(nil, TurnInput{TurnID: "t1", Kind: KindText, AtMS: at, UserText: "我偏爱靠窗的位置", ActualLine: "记下了"})
	long, _ := legacyPromotionEvents(recent, longMemoryLimit("u1"))
	if len(long) != 1 || long[0].Origin != OriginSaid || long[0].Detail != "我偏爱靠窗的位置" || len(long[0].Evidence) == 0 {
		t.Fatalf("explicit preference not retained: %+v", long)
	}
	assoc, _ := ApplyMemory(nil, TurnInput{TurnID: "t2", Kind: KindManual, AtMS: at + 1, HasImage: true, Focus: &Focus{Key: "desk", Detail: "像水母一样的声呐波纹", Confidence: 0.9}, ActualLine: "有点像水母"})
	if got, _ := legacyPromotionEvents(assoc, longMemoryLimit("u1")); len(got) != 0 {
		t.Fatalf("visual association promoted: %+v", got)
	}
	oneOff, _ := ApplyMemory(nil, TurnInput{TurnID: "t3", Kind: KindAuto, AtMS: at + 2, HasImage: true, Focus: &Focus{Key: "light", Detail: "桌面光斑", Confidence: 0.9}, ActualLine: "亮了一下"})
	if got, _ := legacyPromotionEvents(oneOff, longMemoryLimit("u1")); len(got) != 0 {
		t.Fatalf("one-off auto light promoted: %+v", got)
	}
}

func TestReproClearCannotBeResurrectedByInflight(t *testing.T) {
	store, err := OpenArchiveStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	stale := []Memory{{ID: "m1", Origin: OriginSaid, Detail: "我偏爱靠窗", Evidence: []string{"t1"}, LastAtMS: 100, LongTerm: true}}
	if err := store.saveLongMemories("u1", stale); err != nil {
		t.Fatal(err)
	}
	gen, err := store.ClearLongMemoriesWithGeneration("u1", 200)
	if err != nil {
		t.Fatal(err)
	}
	events := []MemoryEvent{{EventID: "said:stale", Kind: MemoryEventSaid, Origin: OriginSaid, Detail: "我偏爱靠窗", Evidence: []string{"t1"}, AtMS: 100}}
	if _, _, err := store.CommitMemoryEvents("u1", memoryGeneration{seq: 0}, events, 100); !errors.Is(err, errStaleGeneration) {
		t.Fatalf("stale commit should be rejected: %v", err)
	}
	got, err := store.loadLongMemories("u1", 1000)
	if err != nil || len(got) != 0 {
		t.Fatalf("cleared rows resurrected: %+v %v", got, err)
	}
	fresh := []MemoryEvent{{EventID: "said:fresh", Kind: MemoryEventSaid, Origin: OriginSaid, Detail: "我偏爱靠窗", Evidence: []string{"t2"}, AtMS: 300}}
	records, _, err := store.CommitMemoryEvents("u1", gen, fresh, 300)
	if err != nil || len(records) != 1 {
		t.Fatalf("fresh commit failed: %+v %v", records, err)
	}
}

func TestReproRepeatedEventIsIdempotent(t *testing.T) {
	at := int64(1_700_000_000_000)
	recent, _ := ApplyMemory(nil, TurnInput{TurnID: "t1", Kind: KindText, AtMS: at, UserText: "我偏爱靠窗的位置", ActualLine: "记下了"})
	first, _ := legacyPromotionEvents(recent, longMemoryLimit("u1"))
	if len(first) != 1 {
		t.Fatalf("setup: %+v", first)
	}
	for i := 0; i < 3; i++ {
		again := AdmitEvents(first, BuildMemoryEvents(TurnInput{TurnID: "t1", Kind: KindText, AtMS: at + int64(i+1), UserText: "我偏爱靠窗的位置"}, recent, longToMemories(first), map[string]bool{}, at+int64(i+1)), longMemoryLimit("u1"), at+int64(i+1))
		if len(again) != 1 || again[0].ID != first[0].ID || again[0].Count != first[0].Count || again[0].LastAtMS != first[0].LastAtMS {
			t.Fatalf("replay changed event: %+v", again)
		}
	}
}

func TestDistinctEventsSameTextRemainSeparate(t *testing.T) {
	at := int64(1_700_000_000_000)
	e1 := MemoryEvent{EventID: "said:turn1", Kind: MemoryEventSaid, Origin: OriginSaid, Detail: "我偏爱靠窗的位置", Evidence: []string{"t1"}, AtMS: at}
	e2 := MemoryEvent{EventID: "said:turn2", Kind: MemoryEventSaid, Origin: OriginSaid, Detail: "我偏爱靠窗的位置", Evidence: []string{"t2"}, AtMS: at + 1000}
	got := AdmitEvents(nil, []MemoryEvent{e1, e2, e1}, longMemoryLimit("u1"), at+1000)
	if len(got) != 2 || got[0].ID == got[1].ID {
		t.Fatalf("distinct events collapsed: %+v", got)
	}
	if dedup := SelectLongRecords(got, nil, nil, at+1000); len(dedup) != 1 {
		t.Fatalf("recall dedup failed: %+v", dedup)
	}
}
