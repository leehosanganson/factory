// Make notes in a folder, as a Worker did before notes were kept in the database.
package main

import (
	"context"
	"log"
	"os"

	"github.com/leehosanganson/factory/internal/projectsfolder"
)

func main() {
	folder, err := projectsfolder.Open(os.Args[1], projectsfolder.Limits{})
	if err == nil {
		err = folder.NewNotebookNamed(context.Background(), os.Args[2], os.Args[3], "")
	}
	if err != nil {
		log.Fatal(err)
	}
}
