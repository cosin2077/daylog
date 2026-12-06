package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type ForgetResult struct {
	Cutoff         time.Time `json:"cutoff"`
	DeletedFrames  int       `json:"deleted_frames"`
	DeletedBatches int       `json:"deleted_batches"`
	TrimmedBatches int       `json:"trimmed_batches"`
	DeletedReports int       `json:"deleted_reports"`
	TrimmedReports int       `json:"trimmed_reports"`
	ClearedLogs    int       `json:"cleared_logs"`
}

func parseFrameIDTime(id string) (time.Time, bool) {
	t, err := time.Parse("20060102T150405.000000000Z", id)
	return t, err == nil
}

// Forget removes local frames, draft entries, pending/archived batches, reports,
// observations, and LLM diagnostic logs recorded at or after cutoff.
func (s *Store) Forget(cutoff time.Time) (ForgetResult, error) {
	cutoff = cutoff.UTC()
	res := ForgetResult{Cutoff: cutoff}
	err := s.locked(func() error {
		forgottenBatches := map[string]bool{}
		countedFrames := map[string]bool{}
		removeFrame := func(f Frame) {
			p, err := s.FramePath(f)
			if err != nil {
				return
			}
			if os.Remove(p) == nil && !countedFrames[f.ID] {
				countedFrames[f.ID] = true
				res.DeletedFrames++
			}
		}

		// 1. Draft
		draftPath := filepath.Join(s.Root, "draft.json")
		var draft Batch
		if err := ReadJSON(draftPath, &draft); err == nil {
			var keptFrames []Frame
			for _, f := range draft.Frames {
				if f.At.Before(cutoff) {
					keptFrames = append(keptFrames, f)
				} else {
					removeFrame(f)
				}
			}
			var keptObs []Observation
			for _, o := range draft.Observations {
				if o.At.Before(cutoff) {
					keptObs = append(keptObs, o)
				}
			}
			if len(keptFrames) == 0 {
				_ = os.Remove(draftPath)
			} else if len(keptFrames) != len(draft.Frames) || len(keptObs) != len(draft.Observations) {
				draft.Frames = keptFrames
				draft.Observations = keptObs
				if draft.End.After(cutoff) {
					draft.End = cutoff
				}
				if !draft.End.After(draft.Start) {
					draft.End = draft.Frames[len(draft.Frames)-1].At.Add(time.Second)
				}
				if err := WriteJSON(draftPath, draft); err != nil {
					return err
				}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}

		// 2. Pending batches
		batchDir := filepath.Join(s.Root, "batches")
		if entries, err := os.ReadDir(batchDir); err == nil {
			for _, entry := range entries {
				if !strings.HasSuffix(entry.Name(), ".json") {
					continue
				}
				id := strings.TrimSuffix(entry.Name(), ".json")
				b, err := s.Batch(id)
				if err != nil || !b.End.After(cutoff) {
					continue
				}
				path := filepath.Join(batchDir, entry.Name())
				if !b.Start.Before(cutoff) {
					for _, f := range b.Frames {
						removeFrame(f)
					}
					_ = os.Remove(path)
					forgottenBatches[b.ID] = true
					res.DeletedBatches++
					continue
				}
				var keptFrames []Frame
				for _, f := range b.Frames {
					if f.At.Before(cutoff) {
						keptFrames = append(keptFrames, f)
					} else {
						removeFrame(f)
					}
				}
				var keptObs []Observation
				for _, o := range b.Observations {
					if o.At.Before(cutoff) {
						keptObs = append(keptObs, o)
					}
				}
				if len(keptFrames) == 0 {
					_ = os.Remove(path)
					forgottenBatches[b.ID] = true
					res.DeletedBatches++
				} else if len(keptFrames) != len(b.Frames) || len(keptObs) != len(b.Observations) {
					b.Frames = keptFrames
					b.Observations = keptObs
					b.End = cutoff
					if !b.End.After(b.Start) {
						b.End = b.Frames[len(b.Frames)-1].At.Add(time.Second)
					}
					if err := WriteJSON(path, b); err != nil {
						return err
					}
					res.TrimmedBatches++
				}
			}
		}

		// 3. Reports and archived batches
		minDay := cutoff.AddDate(0, 0, -1).Format("20060102")
		reportsRoot := filepath.Join(s.Root, "reports")
		if dayDirs, err := os.ReadDir(reportsRoot); err == nil {
			for _, dayDir := range dayDirs {
				if !dayDir.IsDir() || len(dayDir.Name()) != 8 || dayDir.Name() < minDay {
					continue
				}
				dir := filepath.Join(reportsRoot, dayDir.Name())
				files, err := os.ReadDir(dir)
				if err != nil {
					continue
				}
				for _, file := range files {
					if !strings.HasSuffix(file.Name(), ".json") {
						continue
					}
					reportPath := filepath.Join(dir, file.Name())
					var r Report
					if ReadJSON(reportPath, &r) != nil {
						continue
					}
					rStart, rEnd := r.Start, r.End
					if rStart.IsZero() && len(r.Cards) > 0 {
						rStart = r.Cards[0].Start
					}
					if rEnd.IsZero() && len(r.Cards) > 0 {
						rEnd = r.Cards[len(r.Cards)-1].End
					}
					if !rEnd.After(cutoff) {
						continue
					}
					archPath := s.archivePath(r.BatchID)
					if !rStart.Before(cutoff) {
						var arch Batch
						if ReadJSON(archPath, &arch) == nil {
							for _, f := range arch.Frames {
								removeFrame(f)
							}
						}
						_ = os.Remove(archPath)
						_ = os.Remove(reportPath)
						forgottenBatches[r.BatchID] = true
						res.DeletedReports++
						continue
					}
					var keptCards []Card
					for _, c := range r.Cards {
						if !c.Start.Before(cutoff) {
							continue
						}
						if c.End.After(cutoff) {
							c.End = cutoff
							var keptSpans []TimeSpan
							var est int64
							for _, sp := range c.Spans {
								if !sp.Start.Before(cutoff) {
									continue
								}
								if sp.End.After(cutoff) {
									sp.End = cutoff
								}
								if sp.End.After(sp.Start) {
									keptSpans = append(keptSpans, sp)
									est += int64(sp.End.Sub(sp.Start).Seconds())
								}
							}
							c.Spans = keptSpans
							if est > 0 || len(c.Spans) > 0 {
								c.EstimatedSeconds = est
							}
						}
						keptCards = append(keptCards, c)
					}
					var keptTaskObs []TaskObservation
					for _, o := range r.TaskObservations {
						if o.At.Before(cutoff) {
							keptTaskObs = append(keptTaskObs, o)
						}
					}
					var keptUnknown []TimeSpan
					for _, u := range r.UnknownSpans {
						if !u.Start.Before(cutoff) {
							continue
						}
						if u.End.After(cutoff) {
							u.End = cutoff
						}
						if u.End.After(u.Start) {
							keptUnknown = append(keptUnknown, u)
						}
					}
					var arch Batch
					if ReadJSON(archPath, &arch) == nil {
						var keptArchFrames []Frame
						for _, f := range arch.Frames {
							if f.At.Before(cutoff) {
								keptArchFrames = append(keptArchFrames, f)
							} else {
								removeFrame(f)
							}
						}
						if len(keptArchFrames) == 0 {
							_ = os.Remove(archPath)
						} else if len(keptArchFrames) != len(arch.Frames) {
							arch.Frames = keptArchFrames
							arch.End = cutoff
							if !arch.End.After(arch.Start) {
								arch.End = arch.Frames[len(arch.Frames)-1].At.Add(time.Second)
							}
							_ = WriteJSON(archPath, arch)
						}
					}
					if len(keptCards) == 0 && len(keptTaskObs) == 0 {
						_ = os.Remove(reportPath)
						forgottenBatches[r.BatchID] = true
						res.DeletedReports++
					} else {
						r.Cards = keptCards
						r.TaskObservations = keptTaskObs
						r.UnknownSpans = keptUnknown
						if !r.End.IsZero() && r.End.After(cutoff) {
							r.End = cutoff
						}
						if err := WriteJSON(reportPath, r); err != nil {
							return err
						}
						res.TrimmedReports++
					}
				}
			}
		}

		// 4. Orphan frames >= cutoff
		if files, err := s.frameFiles(); err == nil {
			for _, path := range files {
				id := strings.TrimSuffix(filepath.Base(path), ".jpg")
				if ts, ok := parseFrameIDTime(id); ok && !ts.Before(cutoff) {
					if os.Remove(path) == nil && !countedFrames[id] {
						countedFrames[id] = true
						res.DeletedFrames++
					}
				}
			}
		}
		if dateDirs, err := os.ReadDir(filepath.Join(s.Root, "frames")); err == nil {
			for _, dir := range dateDirs {
				if dir.IsDir() {
					_ = os.Remove(filepath.Join(s.Root, "frames", dir.Name()))
				}
			}
		}

		// 5. Observations JSONL >= cutoff
		minLocalDay := cutoff.Local().AddDate(0, 0, -1).Format("2006-01-02")
		obsDir := filepath.Join(s.Root, "observations")
		if entries, err := os.ReadDir(obsDir); err == nil {
			for _, entry := range entries {
				if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
					continue
				}
				day := strings.TrimSuffix(entry.Name(), ".jsonl")
				if day < minLocalDay {
					continue
				}
				p := filepath.Join(obsDir, entry.Name())
				_, _ = filterJSONL(p, func(line []byte) bool {
					var o struct {
						At time.Time `json:"at"`
					}
					if json.Unmarshal(line, &o) != nil {
						return true
					}
					return o.At.Before(cutoff)
				})
			}
		}

		// 6. LLM diagnostic logs >= cutoff or belonging to forgotten batches
		logDir := filepath.Join(s.Root, "logs", "llm")
		if entries, err := os.ReadDir(logDir); err == nil {
			for _, entry := range entries {
				if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".jsonl") {
					continue
				}
				day := strings.TrimSuffix(entry.Name(), ".jsonl")
				if len(day) >= 10 && day[:10] < minLocalDay {
					continue
				}
				p := filepath.Join(logDir, entry.Name())
				removed, _ := filterJSONL(p, func(line []byte) bool {
					var e struct {
						At      time.Time `json:"at"`
						BatchID string    `json:"batch_id"`
					}
					if json.Unmarshal(line, &e) != nil {
						return true
					}
					if forgottenBatches[e.BatchID] || !e.At.Before(cutoff) {
						return false
					}
					return true
				})
				res.ClearedLogs += removed
			}
		}

		// 7. Prune forgotten batch IDs from integration sync manifests so subsequent
		// Notion/export syncs do not misinterpret intentional local erasure as data loss.
		if len(forgottenBatches) > 0 {
			pruneSyncManifests(filepath.Join(s.Root, "integrations"), forgottenBatches)
		}

		// 8. Remove cached HTML report so forgotten screenshots/records don't linger.
		if res.DeletedFrames > 0 || res.DeletedBatches > 0 || res.TrimmedBatches > 0 || res.DeletedReports > 0 || res.TrimmedReports > 0 {
			_ = os.Remove(filepath.Join(s.Root, "reports", "report.html"))
		}
		return nil
	})
	return res, err
}

func pruneSyncManifests(integrationsRoot string, forgotten map[string]bool) {
	if _, err := os.Stat(integrationsRoot); err != nil {
		return
	}
	_ = filepath.WalkDir(integrationsRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if filepath.Base(filepath.Dir(path)) == "manifests" && strings.HasSuffix(d.Name(), ".json") {
			var ids []string
			if ReadJSON(path, &ids) != nil || len(ids) == 0 {
				return nil
			}
			kept := make([]string, 0, len(ids))
			changed := false
			for _, id := range ids {
				if forgotten[id] {
					changed = true
					continue
				}
				kept = append(kept, id)
			}
			if changed {
				_ = WriteJSON(path, kept)
			}
			return nil
		}
		if d.Name() == "sync-state.json" {
			var state map[string]any
			if ReadJSON(path, &state) != nil {
				return nil
			}
			days, ok := state["days"].(map[string]any)
			if !ok {
				return nil
			}
			changed := false
			for dayKey, rawJob := range days {
				job, ok := rawJob.(map[string]any)
				if !ok {
					continue
				}
				rawBatches, ok := job["source_batches"].([]any)
				if !ok {
					continue
				}
				kept := make([]any, 0, len(rawBatches))
				jobChanged := false
				for _, item := range rawBatches {
					if id, ok := item.(string); ok && forgotten[id] {
						jobChanged = true
						continue
					}
					kept = append(kept, item)
				}
				if jobChanged {
					job["source_batches"] = kept
					if job["block_reason"] == "source_incomplete" {
						delete(job, "blocked")
						delete(job, "block_reason")
						delete(job, "last_error")
					}
					days[dayKey] = job
					changed = true
				}
			}
			if changed {
				_ = WriteJSON(path, state)
			}
		}
		return nil
	})
}

func filterJSONL(path string, keep func([]byte) bool) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	var out bytes.Buffer
	removed := 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if keep(line) {
			out.Write(line)
			out.WriteByte('\n')
		} else {
			removed++
		}
	}
	scanErr := scanner.Err()
	f.Close()
	if scanErr != nil || removed == 0 {
		return 0, scanErr
	}
	if out.Len() == 0 {
		return removed, os.Remove(path)
	}
	return removed, writeAtomic(path, out.Bytes())
}
