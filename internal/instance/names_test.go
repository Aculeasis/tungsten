package instance

import "testing"

func TestWindowsNamespace(t *testing.T) {
	want := [...]string{
		"Tungsten", "Tungsten.Client", `Global\TungstenInstaller`,
		"TungstenService", "Tungsten Service", `\\.\pipe\Tungsten.v2`,
	}
	if Dev {
		want = [...]string{
			"Tungsten Dev", "TungstenDev.Client", `Global\TungstenDevInstaller`,
			"TungstenDevService", "Tungsten Dev Service", `\\.\pipe\TungstenDev.v2`,
		}
	}
	if got := [...]string{Name, ClientClass, InstallerMutex, ServiceName, ServiceDir, Pipe}; got != want {
		t.Fatalf("Windows names = %q, want %q", got, want)
	}
}
