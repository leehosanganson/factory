package runtime

import "testing"

// olderWorker is a released or deployed version whose Worker must still work with today's server, because a server
// updates itself before the computers that work for it. It also runs after a newer one, because a person can go back.
// Move it forward only when the server may drop older Workers.
const olderWorker = "c9bfff4fce7ec0dbde50a352f035315f3f0b76be"

func TestPostgresServerWorksWithAnOlderWorker(t *testing.T) {
	f := newWorkerPrograms(t)
	f.agent("2.1.358")
	f.startWorker(f.older(olderWorker))
	f.chooseModel()
	ticket, _ := f.work("", "write the opening hours")
	f.wantFiles(ticket, "write the opening hours")
}
