package gitstore

import "testing"

func TestWorkPath(t *testing.T) {
	for _, name := range []string{"../outside", "a/../../file", "a//b", "/absolute", ".git/config", "dir/.Git/HEAD",
		"file:stream", "..\\escape", "x/./y", "C:/dir/file", "trailing. "} {
		if _, err := workPath(name); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	if _, err := workPath("Каталог с пробелами/файл.txt"); err != nil {
		t.Fatal(err)
	}
}
