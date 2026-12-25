//go:build !windows

package navegador

// Lida pelo Firefox do sistema e pelo Snap, mesmo que ele seja instalado depois.
var firefoxPrefDirs = func() []string { return []string{"/etc/firefox/defaults/pref"} }
