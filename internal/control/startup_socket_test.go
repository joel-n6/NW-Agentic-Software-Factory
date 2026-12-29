package control

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestStartupNoticeCurrentRevisionOnly(t *testing.T) {
	dir, c := startupFixture(t)
	saved, err := providerconfig.Save(t.Context(), dir, "", providerconfig.Empty())
	if err != nil {
		t.Fatal(err)
	}
	c.Revision = saved.Revision
	b := operator.NoticeBinding{Scope: c.Scope, Revision: c.Revision}
	if err := recordStartupHold(dir, c, io.Discard, errors.New("private")); err != nil {
		t.Fatal(err)
	}
	view, err := lookupStartupNotice(t.Context(), dir, b, "")
	if err != nil || view.Reason != "preflight_unavailable" || view.Acknowledged {
		t.Fatal(view, err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := lookupStartupNotice(canceled, dir, b, view.ID); err == nil {
		t.Fatal("accepted canceled receipt")
	}
	next, err := providerconfig.Save(t.Context(), dir, c.Revision, providerconfig.Empty())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lookupStartupNotice(t.Context(), dir, b, view.ID); !errors.Is(err, providerconfig.ErrConflict) {
		t.Fatal(err)
	}
	view.ReadOnly = true
	if historical, err := lookupStartupNotice(t.Context(), dir, b, ""); err != nil || historical != view {
		t.Fatal(historical, err)
	}
	c.Revision = next.Revision
	b.Revision = next.Revision
	if err := recordStartupHold(dir, c, io.Discard, providerconfig.ErrDenied); err != nil {
		t.Fatal(err)
	}
	if _, err := lookupStartupNotice(t.Context(), dir, b, view.ID); !errors.Is(err, providerconfig.ErrConflict) {
		t.Fatal(err)
	}
	v, err := lookupStartupNotice(t.Context(), dir, b, "")
	if err != nil || v.ReadOnly || v.Acknowledged || v.ID == view.ID {
		t.Fatal(v, err)
	}
	v.Acknowledged = true
	if got, err := lookupStartupNotice(t.Context(), dir, b, v.ID); err != nil || got != v {
		t.Fatal(got, err)
	}
	if after, err := providerconfig.Load(dir); err != nil || after.Revision != next.Revision {
		t.Fatal("receipt modified settings", err)
	}
}

func TestAnnouncementAcrossConsoles(t *testing.T) {
	dir, c := startupFixture(t)
	ctx := t.Context()
	saved, err := providerconfig.Save(ctx, dir, "", providerconfig.Empty())
	if err != nil {
		t.Fatal(err)
	}
	c.Revision = saved.Revision
	b := operator.NoticeBinding{Scope: c.Scope, Revision: c.Revision, Installation: controlDigest("installation"), OperatorUID: 501, ServiceUID: 502}
	if err := recordStartupHold(dir, c, io.Discard, errors.New("private")); err != nil {
		t.Fatal(err)
	}
	current, err := lookupStartupNotice(ctx, dir, b, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claimAnnouncement(ctx, dir, b, controlDigest("stale")); err == nil {
		t.Fatal("stale announcement")
	}
	results := make(chan bool, 8)
	for range cap(results) {
		go func() {
			got, e := claimAnnouncement(ctx, dir, b, current.ID)
			if e != nil || got.ID != current.ID || got.Acknowledged {
				t.Error(got, e)
			}
			results <- got.Announce
		}()
	}
	winners := 0
	for range cap(results) {
		if <-results {
			winners++
		}
	}
	if winners != 1 {
		t.Fatal(winners)
	}
	if got, e := lookupStartupNotice(ctx, dir, b, ""); e != nil || got != current {
		t.Fatal("claim changed decision", got, e)
	}
	if _, e := lookupStartupNotice(ctx, dir, b, current.ID); e != nil {
		t.Fatal(e)
	}
	if got, e := claimAnnouncement(ctx, dir, b, current.ID); e != nil || got.Announce || !got.Acknowledged {
		t.Fatal(got, e)
	}
	if _, e := providerconfig.Save(ctx, dir, c.Revision, providerconfig.Empty()); e != nil {
		t.Fatal(e)
	}
	if _, e := claimAnnouncement(ctx, dir, b, current.ID); e == nil {
		t.Fatal("stale settings accepted")
	}
}
