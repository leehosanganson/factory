// Seed a database notebook with notes that the browser would take long to write.
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	jobs "github.com/leehosanganson/factory/internal/jobs"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	ctx := context.Background()
	store, err := jobs.OpenPostgresServerStore(os.Args[1], jobs.Config{QueueCapacity: 4, MaxConcurrentJobs: 2, MaxRecords: 16, MaxEventsPerJob: 8, MaxTaskBytes: 1024})
	check(err)
	defer store.Close()
	change := jobs.NoteChange{Actor: "you"}
	if len(os.Args) > 2 {
		note, _, err := store.ReadNote(ctx, "trails", "pages/Packing list.md")
		check(err)
		_, err = store.SaveNote(ctx, note.NoteRef, "Bring a raincoat and gloves.", note.Hash, change)
		check(err)
		return
	}
	check(store.CreateNotebook(ctx, "trails", "Trails"))
	for name, text := range map[string]string{"Packing list": "Bring a raincoat.", "Campsite": "Camp by the lake.", "Bus times": "Last bus at 6 pm."} {
		_, err := store.CreateNote(ctx, "trails", "pages/"+name+".md", text, change)
		check(err)
	}
	ticket, _, err := store.AdmitSessionThreadAs("trip", "local-operator", jobs.Request{Repository: "trails", Task: "Update the trip notes"})
	check(err)
	fmt.Print(ticket.Thread.ID)
}
