package browser

import "testing"

func TestCommand(t *testing.T) {
	name, args, err := command("linux", "https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	if name != "xdg-open" || len(args) != 1 || args[0] != "https://example.com" {
		t.Fatalf("unexpected command: %s %v", name, args)
	}
}
