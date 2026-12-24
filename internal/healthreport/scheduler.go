// The scheduling: what is due on a trigger, and how one report is made.

package healthreport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// job is one report to make.
type job struct {
	key   string // the state it updates
	kind  agentproto.PhoneReportKind
	day   string // Health only
	least time.Duration
}

// reportDue looks what every kind owes on this trigger and reports it. The
// channel it returns closes once every report it started is over.
func (r *Reporter) reportDue(reason string) <-chan struct{} {
	done := make(chan struct{})
	if r == nil || r.service == nil {
		close(done)
		return done
	}
	now := r.now()
	access := r.service.Access()
	var jobs []job
	var statuses []agentproto.PhoneReportKind
	var accesses []string
	r.mu.Lock()
	for _, k := range agentproto.PhoneReportKinds {
		a := strings.TrimSpace(access[k.Name])
		if a != agentproto.DeviceAllowed {
			// Where the app is not allowed, the phone says so once, so the
			// bot can tell the user how to allow it. A word that could not
			// be delivered waits for the spacing too, so a server that is
			// away is not asked every minute.
			if r.statusSent[k.Name] != "access:"+a {
				if last := r.statusAt[k.Name]; last == 0 || now.Sub(time.UnixMilli(last)) >= k.Least {
					r.statusAt[k.Name] = now.UnixMilli()
					statuses = append(statuses, k)
					accesses = append(accesses, a)
				}
			}
			continue
		}
		for _, j := range r.dueLocked(k, now, r.spacing(reason, k)) {
			if r.running[j.key] {
				continue
			}
			if last := r.state.Kinds[j.key].LastAttemptMs; last > 0 && now.Sub(time.UnixMilli(last)) < j.least {
				continue
			}
			r.running[j.key] = true
			jobs = append(jobs, j)
		}
	}
	r.mu.Unlock()
	var wg sync.WaitGroup
	for i, k := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.sendStatus(k, accesses[i])
		}()
	}
	for _, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.run(j, reason)
		}()
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	return done
}

// dueLocked says which reports of a kind are due now. A kind is due when it
// never reported, when its interval passed since its last success, or when
// its last attempt failed: a failed attempt never counts as a success, so the
// kind stays overdue until a report goes through. Health also owes the day
// before once the day changes, because that day is whole now, and its report
// of today is due whenever the day changed, whatever the interval says.
func (r *Reporter) dueLocked(k agentproto.PhoneReportKind, now time.Time, least time.Duration) []job {
	st := r.state.Kinds[k.Name]
	due := st.LastSuccessMs == 0 || now.Sub(time.UnixMilli(st.LastSuccessMs)) > k.Interval || st.Failure != ""
	jobs := make([]job, 0, 2)
	day := ""
	if k.Name == agentproto.ReportHealth {
		day = now.Format(agentproto.PhoneReportDayLayout)
		yesterday := now.AddDate(0, 0, -1).Format(agentproto.PhoneReportDayLayout)
		due = due || st.Day != day
		if r.state.Kinds[prevKey].PrevDone != yesterday {
			jobs = append(jobs, job{key: prevKey, kind: k, day: yesterday, least: least})
		}
	}
	if due {
		jobs = append(jobs, job{key: k.Name, kind: k, day: day, least: least})
	}
	return jobs
}

// spacing is how long after an attempt a trigger waits before another. The
// start and the link coming back say the world changed, so they wait for
// nothing; the window after the user leaves is short; every other trigger
// waits the kind's least, so a failure is not retried in a loop.
func (r *Reporter) spacing(reason string, k agentproto.PhoneReportKind) time.Duration {
	switch reason {
	case "start", "link":
		return 0
	case "background":
		return backgroundLeast
	}
	return k.Least
}

// run collects one report and sends it. A report that could not be collected
// still goes out, with the problem and no data, so the bot knows why the
// last good one is old; a report that could not be sent is tried again at
// the next trigger once the spacing passed.
func (r *Reporter) run(j job, reason string) {
	defer func() {
		r.mu.Lock()
		delete(r.running, j.key)
		r.mu.Unlock()
	}()
	k := j.kind
	now := r.now()
	r.mu.Lock()
	st := r.state.Kinds[j.key]
	st.LastAttemptMs = now.UnixMilli()
	r.state.Kinds[j.key] = st
	r.mu.Unlock()
	r.persist()
	args := ""
	if j.day != "" {
		args = fmt.Sprintf(`{"day":%q}`, j.day)
	}
	ctx, cancel := context.WithTimeout(context.Background(), k.Wait)
	answer, err := r.service.Run(ctx, k.Name, k.Action, args)
	cancel()
	in := agentproto.BotPhoneReport{
		Kind:         k.Name,
		ClientID:     r.client(),
		Device:       r.device(),
		Platform:     runtime.GOOS,
		Day:          j.day,
		ReportedAtMs: now.UnixMilli(),
		Access:       agentproto.DeviceAllowed,
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		in.Problem = fmt.Sprintf("the phone did not finish reading %s in time", k.Title)
	case err != nil:
		in.Problem = err.Error()
	case answer.Problem != "":
		in.Problem = answer.Problem
	case !json.Valid([]byte(answer.Result)):
		in.Problem = "the phone gave no readable report"
	default:
		in.Data = json.RawMessage(answer.Result)
	}
	sctx, scancel := context.WithTimeout(context.Background(), sendWait)
	sendErr := r.send(sctx, in)
	scancel()
	r.mu.Lock()
	st = r.state.Kinds[j.key]
	switch {
	case sendErr != nil:
		st.Failure = sendErr.Error()
	case in.Problem != "":
		st.Failure = in.Problem
	default:
		st.LastSuccessMs = now.UnixMilli()
		st.Failure = ""
		if j.day != "" {
			st.Day = j.day
		}
		if j.key == prevKey {
			st.PrevDone = j.day
		}
	}
	r.state.Kinds[j.key] = st
	r.mu.Unlock()
	r.persist()
	switch {
	case sendErr != nil:
		r.logf("phone report: %s%s (%s), %d bytes, was not sent: %v", k.Title, dayWord(j.day), reason, len(in.Data), sendErr)
	case in.Problem != "":
		r.logf("phone report: %s%s (%s) could not be read: %s", k.Title, dayWord(j.day), reason, in.Problem)
	default:
		r.logf("phone report: %s%s (%s) sent, %d bytes", k.Title, dayWord(j.day), reason, len(in.Data))
	}
}

// sendStatus tells the server where an app stands on the phone, once per
// state, so the bot can tell the user how to allow it. It sends no data and
// never asks the user.
func (r *Reporter) sendStatus(k agentproto.PhoneReportKind, access string) {
	key := "access:" + access
	r.mu.Lock()
	if r.statusSent[k.Name] == key {
		r.mu.Unlock()
		return
	}
	r.statusSent[k.Name] = key
	r.mu.Unlock()
	in := agentproto.BotPhoneReport{
		Kind:         k.Name,
		ClientID:     r.client(),
		Device:       r.device(),
		Platform:     runtime.GOOS,
		ReportedAtMs: r.now().UnixMilli(),
		Access:       access,
	}
	switch access {
	case agentproto.DeviceAsk:
		in.Problem = "The user has not allowed " + k.Title + " on the phone yet. Ask them to open Kong on the phone and allow it."
	case agentproto.DeviceDenied:
		in.Problem = "The user turned " + k.Title + " off for Kong on the phone. They can change that in the phone's Settings, then Kong."
	case "":
		in.Problem = "This device has no " + k.Title + " app."
	}
	ctx, cancel := context.WithTimeout(context.Background(), sendWait)
	defer cancel()
	if err := r.send(ctx, in); err != nil {
		r.mu.Lock()
		if r.statusSent[k.Name] == key {
			r.statusSent[k.Name] = ""
		}
		r.mu.Unlock()
		r.logf("phone report: where %s stands was not sent: %v", k.Title, err)
		return
	}
	r.logf("phone report: where %s stands (%s) sent", k.Title, firstNonEmpty(access, "none"))
}

// persist writes the state whole, under the lock, so a reader never marshals
// it while a report changes it.
func (r *Reporter) persist() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.store.Save(r.state); err != nil {
		r.logf("phone report: the state was not kept: %v", err)
	}
}

func dayWord(day string) string {
	if day == "" {
		return ""
	}
	return " for " + day
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
