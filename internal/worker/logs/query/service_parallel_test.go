package query

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/logs/catalog"
	"github.com/wcpe/JianManager/internal/worker/logs/logtypes"
)

// 同一日的多个目标应同时进入读取。用同步屏障验证重叠，避免依赖宿主机调度耗时。
func TestSearch_FetchesRangesInParallel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n = 8

		c := catalog.New(nil)
		from := time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC)
		day := from.Format("2006-01-02")
		for i := 0; i < n; i++ {
			key := catalog.PartitionKey{
				StorageNamespace: fmt.Sprintf("ns/game-%d", i),
				UTCDay:           day,
			}
			rec := catalog.NewStableRecord(key, catalog.OwnerHot, 1, "hot-g1")
			rec.PublishedProjection = &catalog.PublishedProjection{
				ManifestVersion:    "pv-1",
				CoverageComplete:   true,
				QueryLocationDirID: "hot-g1",
				QueryGeneration:    1,
				ClosedVisibleSeq:   map[string]uint64{key.String(): 10},
			}
			require.NoError(t, c.Put(rec))
		}

		entered := make(chan struct{}, n)
		release := make(chan struct{})
		client := FuncRangeClient{
			SearchFn: func(ctx context.Context, rng AuthoritativeRange, q RangeQuery) (RangeResult, error) {
				entered <- struct{}{}
				<-release
				return RangeResult{
					Items:     []logtypes.Event{buildEvent("src", "g1", 1, 2, from.Format(time.RFC3339), "m")},
					Exhausted: true,
				}, nil
			},
		}
		svc := NewService(NewPlanner(c, nil), client, "test-build")

		done := make(chan SearchResponse, 1)
		go func() {
			done <- svc.Search(context.Background(), QueryRequest{
				RequestID: "parallel-1",
				TimeRange: TimeRange{
					FromUTC: from.Format(time.RFC3339),
					ToUTC:   from.AddDate(0, 0, 1).Format(time.RFC3339),
				},
				Budget: Budget{Limit: 100},
			})
		}()
		synctest.Wait()
		parallel := len(entered)
		close(release)
		resp := <-done

		require.Nil(t, resp.Err)
		// 每个 range 各返回 1 条，合并后应恰好 n 条：顺序无关的合并语义未被并发破坏。
		require.Len(t, resp.Items, n)
		require.GreaterOrEqual(t, parallel, 2, "缺少并行读取")
		require.Len(t, entered, n)
	})
}
