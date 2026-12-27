package fileio

import "os"

// IgnoreNotifications reports whether the person turned off the file
// notifications of the operating system with CRUDE_FILE_EVENTS=off. Crude then
// finds changes only by looking, as on a disk that sends none. It helps to find
// out whether a problem comes from lost notifications.
func IgnoreNotifications() bool { return os.Getenv("CRUDE_FILE_EVENTS") == "off" }
