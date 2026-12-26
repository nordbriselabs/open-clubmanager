package handlers

import "os"

// checkWritable returns an error if the app may not write to the existing file
// at path. Opening and closing it is safe here, also for the open database: on
// Windows a lock belongs to its handle.
func checkWritable(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	return f.Close()
}
