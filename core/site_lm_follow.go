package core

// Custom extension: loads that do not follow their load management limit, see
// core/lm/follow.go. After lm.FollowCycles cycles load management no longer
// counts on such a load to give way.

import (
	"time"

	"github.com/evcc-io/evcc/core/lm"
)

// checkLmFollowing runs once per cycle, after every load has been limited
func (site *Site) checkLmFollowing() {
	for _, c := range site.lmm().CheckFollowing() {
		name := c.Load.GetTitle()

		if !c.Ignored {
			site.log.INFO.Printf("load management: %s follows its limit again", name)
			continue
		}

		site.log.WARN.Printf("load management: %s draws %.0fW but was allowed %.0fW, no longer counted on to give way", name, c.Power, c.Allowed)
		site.lmm().AddEvent(lm.Event{At: time.Now(), Type: lm.EventNotFollowing, Load: name, A: c.Power, B: c.Allowed})
	}
}
