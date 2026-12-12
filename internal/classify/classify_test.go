package classify

import "testing"

func TestClassify(t *testing.T) {
	cases := []struct {
		name  string
		files []File
		want  bool
	}{
		{"single mp4", []File{{Path: "movie.mp4", Size: 700 << 20}}, true},
		{"mkv with srt", []File{{Path: "show.mkv", Size: 1 << 30}, {Path: "show.srt", Size: 40 << 10}}, true},
		{"rar pack", []File{{Path: "rls.rar", Size: 500 << 20}, {Path: "rls.r00", Size: 500 << 20}}, false},
		{"zip only", []File{{Path: "data.zip", Size: 100 << 20}}, false},
		{"split archives", []File{{Path: "x.001", Size: 100 << 20}, {Path: "x.002", Size: 100 << 20}}, false},
		{"video dominates archive", []File{{Path: "film.mkv", Size: 4 << 30}, {Path: "extra.zip", Size: 10 << 20}}, true},
		// Extensions are no longer an allow-list: these must not be rejected for a
		// suffix FluxTorrent does not know. The player decides what it can play.
		{"m2ts rip", []File{{Path: "disc.m2ts", Size: 20 << 30}}, true},
		{"unknown extension", []File{{Path: "movie.xyz", Size: 2 << 30}}, true},
		{"text only", []File{{Path: "readme.txt", Size: 1 << 10}}, true},
		{"mostly archives", []File{{Path: "pack.rar", Size: 3 << 30}, {Path: "sample.avi", Size: 10 << 20}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Classify(c.files)
			if got.Playable != c.want {
				t.Fatalf("Classify(%s) playable=%v, want %v (warning=%q)", c.name, got.Playable, c.want, got.Warning)
			}
			if !got.Playable && got.Warning == "" {
				t.Errorf("expected a warning for unplayable %s", c.name)
			}
		})
	}
}

func TestIsArchive(t *testing.T) {
	for _, p := range []string{"a.rar", "a.ZIP", "a.7z", "a.tar", "a.gz", "a.r00", "a.r99", "a.001", "a.999"} {
		if !IsArchive(p) {
			t.Errorf("IsArchive(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"a.mkv", "a.m2ts", "a.avi", "a.mpg", "a.txt", "a.mp4"} {
		if IsArchive(p) {
			t.Errorf("IsArchive(%q) = true, want false", p)
		}
	}
}
