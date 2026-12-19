package profile

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

// fakeTrial has six clips whose scores depend on the clip and the CRF, and
// whose runs finish in the opposite order they started.
func fakeTrial(parallel int, running *atomic.Int32, widest *atomic.Int32) *detailTrial {
	clips := []string{"a", "b", "c", "d", "e", "f"}
	trial := &detailTrial{clips: clips, parallel: parallel, attempts: 3,
		thresholds: DefaultThresholds(), duration: 6000,
		progress:    func(string, float64) {},
		sourceEdges: []float64{10, 10, 10, 10, 10, 10},
		spots: []weightedSpot{{Kind: difficultyHard, Weight: .1}, {Kind: difficultyHard, Weight: .1},
			{Kind: difficultyTypical, Weight: .2}, {Kind: difficultyTypical, Weight: .2},
			{Kind: difficultyEasy, Weight: .2}, {Kind: difficultyEasy, Weight: .2}}}
	trial.score = func(ctx context.Context, index int, quality float64) (clipScore, error) {
		now := running.Add(1)
		for {
			old := widest.Load()
			if now <= old || widest.CompareAndSwap(old, now) {
				break
			}
		}
		time.Sleep(time.Duration(6-index) * 3 * time.Millisecond)
		running.Add(-1)
		return clipScore{Size: int64(1e6 * (1 + float64(index)) / quality),
			Detail: 0.001 * float64(index+1), Edges: 9 - float64(index)/10, XPSNR: 40 + float64(index),
			Cambi: 0.1 * float64(index), VMAF: []float64{90 + float64(index), 95 + float64(index)}}, nil
	}
	return trial
}

func TestClipsRunInParallelGiveTheSameResultAsOneAtATime(t *testing.T) {
	var running, widest atomic.Int32
	serial := fakeTrial(1, &running, &widest)
	want, err := serial.measure(context.Background(), 28)
	if err != nil {
		t.Fatal(err)
	}
	if widest.Load() != 1 {
		t.Errorf("serial run had %d clips at once", widest.Load())
	}
	widest.Store(0)
	parallel := fakeTrial(4, &running, &widest)
	got, err := parallel.measure(context.Background(), 28)
	if err != nil {
		t.Fatal(err)
	}
	if widest.Load() < 2 {
		t.Errorf("parallel run never had two clips at once (%d)", widest.Load())
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parallel result %+v differs from serial %+v", got, want)
	}
	if !reflect.DeepEqual(parallel.scores, serial.scores) {
		t.Errorf("measures differ: %+v vs %+v", parallel.scores, serial.scores)
	}
}

func TestAFailingClipStopsTheTrialWithItsError(t *testing.T) {
	var running, widest atomic.Int32
	trial := fakeTrial(3, &running, &widest)
	boom := errors.New("worker went away")
	inner := trial.score
	trial.score = func(ctx context.Context, index int, quality float64) (clipScore, error) {
		if index == 2 {
			return clipScore{}, boom
		}
		return inner(ctx, index, quality)
	}
	if _, err := trial.measure(context.Background(), 28); !errors.Is(err, boom) {
		t.Errorf("got %v, want the clip's error", err)
	}
	if trial.tries != 0 {
		t.Error("a failed trial must not count as a try")
	}
}
