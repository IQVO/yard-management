package bdd

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/cucumber/godog"

	"github.com/claudioed/yard-management/internal/application/views"
)

// registerDisplacementSteps are the steps of DisplacedTrailerRelocation (ADR 0022).
func registerDisplacementSteps(sc *godog.ScenarioContext, w *world) {
	sc.Step(`^the door "([^"]*)" is closed from (\d+) minutes from now for (\d+) hours?$`, w.givenFutureClosure)
	sc.Step(`^the door closure sweep runs$`, func() { w.send(http.MethodPost, "/door-closure-sweeps", nil) })
}

func (w *world) givenFutureClosure(door, inMinutes, hours string) error {
	site, err := w.siteOfDoor(door)
	if err != nil {
		return err
	}
	m, _ := strconv.Atoi(inMinutes)
	h, _ := strconv.Atoi(hours)
	from := w.env.Store.Now().Add(time.Duration(m) * time.Minute)
	return w.env.Yard.ScheduleClosure(context.Background(), w.eventID(), views.Closure{
		ID: "clo-" + door, SiteID: site, DoorCode: door, From: from, To: from.Add(time.Duration(h) * time.Hour),
	})
}
