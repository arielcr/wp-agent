package tools

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/arielcr/wp-agent/internal/domain"
)

var cronArgv = acme.Args(false, "cron", "event", "list", "--fields=hook,next_run_gmt,recurrence")

func TestListCronEvents(t *testing.T) {
	list := `[
	{"hook":"b_hook","next_run_gmt":"2026-12-21 18:00:00","recurrence":"1 hour"},
	{"hook":"a_hook","next_run_gmt":"2026-12-21 17:00:00","recurrence":"Non-repeating"},
	{"hook":"b_hook","next_run_gmt":"2026-12-21 19:00:00","recurrence":"1 hour"},
	{"hook":"a_hook","next_run_gmt":"2026-12-21 18:00:00","recurrence":"Non-repeating"},
	{"hook":"c_hook","next_run_gmt":"2026-12-21 18:00:00","recurrence":"12 hours"}]`
	r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: list})

	res, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Equal(t, [][]string{cronArgv}, argvs(r))
	at := func(h, m int) time.Time { return time.Date(2026, 12, 21, h, m, 0, 0, time.UTC) }
	assert.Equal(t, []domain.CronEvent{
		{Hook: "a_hook", NextRun: at(17, 0), Recurrence: "Non-repeating"},
		{Hook: "a_hook", NextRun: at(18, 0), Recurrence: "Non-repeating"},
		{Hook: "b_hook", NextRun: at(18, 0), Recurrence: "1 hour"},
		{Hook: "c_hook", NextRun: at(18, 0), Recurrence: "12 hours"},
		{Hook: "b_hook", NextRun: at(19, 0), Recurrence: "1 hour"},
	}, res.Facts.Cron.Events)
	assert.Equal(t, time.UTC, res.Facts.Cron.Events[0].NextRun.Location())
	assert.Equal(t, "5 events, 3 hooks", res.Summary)
	assert.Empty(t, res.Facts.Missing)

	lines := strings.Split(strings.TrimSpace(res.Content), "\n")
	assert.Equal(t, "5 events, 3 hooks. Times are UTC.", lines[0])
	assert.Equal(t, []string{
		"- a_hook: 2 events, next 2026-12-21 17:00:00, recurrence Non-repeating",
		"- b_hook: 2 events, next 2026-12-21 18:00:00, recurrence 1 hour",
		"- c_hook: 1 event, next 2026-12-21 18:00:00, recurrence 12 hours",
	}, lines[1:])
}

func TestListCronEventsShowsEveryRecurrenceOfAHook(t *testing.T) {
	list := `[
	{"hook":"h","next_run_gmt":"2026-12-21 18:00:00","recurrence":"1 hour"},
	{"hook":"h","next_run_gmt":"2026-12-21 18:00:00","recurrence":"1 day"},
	{"hook":"h","next_run_gmt":"2026-12-21 19:00:00","recurrence":"1 hour"}]`
	r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: list})

	res, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Contains(t, res.Content, "- h: 3 events, next 2026-12-21 18:00:00, recurrence 1 day, 1 hour")
	assert.Equal(t, []string{"1 day", "1 hour", "1 hour"}, []string{
		res.Facts.Cron.Events[0].Recurrence, res.Facts.Cron.Events[1].Recurrence, res.Facts.Cron.Events[2].Recurrence,
	},
		"recurrence breaks a tie of hook and time")
}

func TestListCronEventsDecodesEveryFixture(t *testing.T) {
	for _, v := range wpVersions {
		t.Run(v, func(t *testing.T) {
			r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: fixture(t, v, "cron_event_list.json")})

			res, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)

			require.NoError(t, err)
			assert.Len(t, res.Facts.Cron.Events, 16)
			assert.Equal(t, time.Date(2026, 12, 22, 19, 18, 26, 0, time.UTC), res.Facts.Cron.Events[0].NextRun)
			assert.Contains(t, res.Content, "- woocommerce_cleanup_sessions: 1 event")
			assert.Contains(t, res.Content, "- acme_forms_check_update: 1 event", "acme-forms' own update check")
		})
	}
}

func TestListCronEventsNeverRequestsArguments(t *testing.T) {
	r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: `[]`})

	_, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.NotContains(t, strings.Join(r.Calls[0].Argv, " "), "args")
}

func TestListCronEventsUnreadableTimeKeepsTheEvent(t *testing.T) {
	list := `[{"hook":"x","next_run_gmt":"soon","recurrence":""},{"hook":"y","next_run_gmt":"2026-12-21 18:00:00","recurrence":"1 day"}]`
	r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: list})

	res, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)

	require.NoError(t, err)
	require.Len(t, res.Facts.Cron.Events, 2)
	assert.True(t, res.Facts.Cron.Events[1].NextRun.IsZero(), "unreadable times sort last")
	assert.Contains(t, res.Content, "- x: 1 event, next time unknown")
	assert.NotContains(t, res.Content, "recurrence \n", "no empty recurrence")
}

func TestListCronEventsNextRunIsTheFirstReadableOne(t *testing.T) {
	list := `[{"hook":"x","next_run_gmt":"","recurrence":"1 day"},{"hook":"x","next_run_gmt":"2026-12-21 18:00:00","recurrence":"1 day"}]`
	r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: list})

	res, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.Contains(t, res.Content, "- x: 2 events, next 2026-12-21 18:00:00, recurrence 1 day")
}

func TestListCronEventsNone(t *testing.T) {
	for _, out := range []string{`[]`, loginBanner + `[]`} {
		r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: out})

		res, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)

		require.NoError(t, err)
		assert.NotNil(t, res.Facts.Cron)
		assert.Empty(t, res.Facts.Cron.Events)
		assert.Equal(t, "0 events, 0 hooks", res.Summary)
	}
}

// WP-CLI 2.10, 2.12 and 3.0 all print [] when nothing is scheduled, so output
// without any JSON, a login banner alone included, means the command didn't
// work: it must fail, not report an empty schedule.
func TestListCronEventsWithoutJSONFails(t *testing.T) {
	for _, out := range []string{``, "\n", loginBanner, `[{"hook":"a_hook",`} {
		r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: out})

		res, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)

		require.Error(t, err, "%q", out)
		assert.Nil(t, res.Facts.Cron)
	}
}

func TestListCronEventsLimitsTheContent(t *testing.T) {
	var rows []string
	for i := 0; i < 1000; i++ {
		rows = append(rows, fmt.Sprintf(`{"hook":"acme_a_rather_long_hook_name_%04d","next_run_gmt":"2026-12-21 18:00:00","recurrence":"1 day"}`, i))
	}
	r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: "[" + strings.Join(rows, ",") + "]"})

	res, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)

	require.NoError(t, err)
	assert.LessOrEqual(t, len(res.Content), maxListBytes+200)
	assert.Contains(t, res.Content, "not shown")
	assert.Len(t, res.Facts.Cron.Events, 1000, "the facts keep every event")
}

func TestListCronEventsErrors(t *testing.T) {
	t.Run("command fails", func(t *testing.T) {
		r := newFakeRunner(t).Answer(cronArgv, Output{ExitCode: 1, Stderr: "Error: boom"})
		_, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "boom")
	})
	t.Run("bad output", func(t *testing.T) {
		r := newFakeRunner(t).Answer(cronArgv, Output{Stdout: `nope`})
		_, err := testSet(t, r).listCronEvents().Execute(context.Background(), nil)
		require.Error(t, err)
	})
	t.Run("parameters", func(t *testing.T) {
		_, err := testSet(t, newFakeRunner(t)).listCronEvents().Execute(context.Background(), []byte(`{"x":1}`))
		assert.Equal(t, domain.KindInvalidParams, domain.KindOf(err))
	})
}
