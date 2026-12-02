// Package brush describes downloader observations used by brush maintenance.
package brush

type Task struct {
	ID, Name                    string
	Active, Completed, Limited  bool
	Added, Finished, LastActive int64
	Uploaded, Downloaded, Size  int64
	Ratio                       float64
}
