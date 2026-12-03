package gitsrc

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	must.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
	must.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func TestWorkingTree_ReadFile(T *testing.T) {
	T.Parallel()

	T.Run("reads a file under the root", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, filepath.Join(root, "pkg", "a.go"), "package a\n")

		data, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "pkg/a.go")
		must.NoError(t, err)
		test.Eq(t, "package a\n", string(data))
	})

	T.Run("accepts backslash separators", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, filepath.Join(root, "pkg", "a.go"), "package a\n")

		_, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", `pkg\a.go`)
		test.NoError(t, err)
	})

	T.Run("reports a missing file", func(t *testing.T) {
		t.Parallel()

		_, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), t.TempDir(), "", "nope.go")
		test.ErrorIs(t, err, ErrNotFound)
	})

	T.Run("refuses a directory", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, filepath.Join(root, "pkg", "a.go"), "package a\n")

		_, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "pkg")
		test.ErrorIs(t, err, ErrIsDirectory)
	})

	T.Run("refuses a path that climbs out of the root", func(t *testing.T) {
		t.Parallel()

		parent := t.TempDir()
		root := filepath.Join(parent, "repo")
		writeFile(t, filepath.Join(root, "a.go"), "package a\n")
		writeFile(t, filepath.Join(parent, "secret"), "hunter2\n")

		src := NewWorkingTree(nil, nil)

		_, err := src.ReadFile(t.Context(), root, "", "../secret")
		test.ErrorIs(t, err, ErrEscapesRoot)

		_, err = src.ReadFile(t.Context(), root, "", "sub/../../secret")
		test.ErrorIs(t, err, ErrEscapesRoot)

		_, err = src.ReadFile(t.Context(), root, "", filepath.Join(parent, "secret"))
		test.ErrorIs(t, err, ErrEscapesRoot)
	})

	T.Run("refuses a symlink that leaves the root", func(t *testing.T) {
		t.Parallel()

		parent := t.TempDir()
		root := filepath.Join(parent, "repo")
		writeFile(t, filepath.Join(root, "a.go"), "package a\n")
		writeFile(t, filepath.Join(parent, "secret"), "hunter2\n")
		must.NoError(t, os.Symlink(filepath.Join(parent, "secret"), filepath.Join(root, "link")))

		_, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "link")
		test.ErrorIs(t, err, ErrEscapesRoot)
	})

	T.Run("follows a symlink that stays inside the root", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, filepath.Join(root, "a.go"), "package a\n")
		must.NoError(t, os.Symlink(filepath.Join(root, "a.go"), filepath.Join(root, "link.go")))

		data, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "link.go")
		must.NoError(t, err)
		test.Eq(t, "package a\n", string(data))
	})
}

func TestWorkingTree_ReadDir(T *testing.T) {
	T.Parallel()

	T.Run("lists directories first and hides .git", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, filepath.Join(root, "b.go"), "")
		writeFile(t, filepath.Join(root, "a.go"), "")
		writeFile(t, filepath.Join(root, "zdir", "x.go"), "")
		writeFile(t, filepath.Join(root, ".git", "HEAD"), "")

		entries, err := NewWorkingTree(nil, nil).ReadDir(t.Context(), root, "", "")
		must.NoError(t, err)
		test.Eq(t, []Entry{{Name: "zdir", IsDir: true}, {Name: "a.go"}, {Name: "b.go"}}, entries)
	})

	T.Run("refuses a file", func(t *testing.T) {
		t.Parallel()

		root := t.TempDir()
		writeFile(t, filepath.Join(root, "a.go"), "")

		_, err := NewWorkingTree(nil, nil).ReadDir(t.Context(), root, "", "a.go")
		test.ErrorIs(t, err, ErrNotDirectory)
	})
}

// escapeRepo builds parent/repo with a file in it, and things beside it that
// nothing may reach: parent/secret and parent/outside/b.go.
func escapeRepo(t *testing.T) (parent, root string) {
	t.Helper()

	// The real name: on macOS the temporary folder is behind a symlink.
	parent, err := filepath.EvalSymlinks(t.TempDir())
	must.NoError(t, err)

	root = filepath.Join(parent, "repo")
	writeFile(t, filepath.Join(root, "pkg", "a.go"), "package a\n")
	writeFile(t, filepath.Join(parent, "secret"), "hunter2\n")
	writeFile(t, filepath.Join(parent, "outside", "b.go"), "package b\n")

	return parent, root
}

func TestWorkingTree_ReadFile_links(T *testing.T) {
	T.Parallel()

	T.Run("reads through a root that is itself a symlink", func(t *testing.T) {
		t.Parallel()

		parent, root := escapeRepo(t)
		alias := filepath.Join(parent, "alias")
		must.NoError(t, os.Symlink(root, alias))

		src := NewWorkingTree(nil, nil)

		data, err := src.ReadFile(t.Context(), alias, "", "pkg/a.go")
		must.NoError(t, err)
		test.Eq(t, "package a\n", string(data))

		_, err = src.ReadFile(t.Context(), alias, "", "../secret")
		test.ErrorIs(t, err, ErrEscapesRoot)
	})

	T.Run("follows an absolute link written against either name of the root", func(t *testing.T) {
		t.Parallel()

		parent, root := escapeRepo(t)
		alias := filepath.Join(parent, "alias")
		must.NoError(t, os.Symlink(root, alias))
		must.NoError(t, os.Symlink(filepath.Join(alias, "pkg", "a.go"), filepath.Join(root, "by-alias.go")))
		must.NoError(t, os.Symlink(filepath.Join(root, "pkg", "a.go"), filepath.Join(root, "by-real.go")))

		src := NewWorkingTree(nil, nil)

		for _, name := range []string{"by-alias.go", "by-real.go"} {
			data, err := src.ReadFile(t.Context(), alias, "", name)
			must.NoError(t, err, must.Sprint(name))
			test.Eq(t, "package a\n", string(data))
		}
	})

	T.Run("follows a relative link that stays inside the root", func(t *testing.T) {
		t.Parallel()

		_, root := escapeRepo(t)
		must.NoError(t, os.Symlink("../pkg/a.go", filepath.Join(root, "pkg", "link.go")))

		data, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "pkg/link.go")
		must.NoError(t, err)
		test.Eq(t, "package a\n", string(data))
	})

	T.Run("follows a chain of links that stays inside the root", func(t *testing.T) {
		t.Parallel()

		_, root := escapeRepo(t)
		// first -> second (relative) -> the directory (absolute), then a file under it.
		must.NoError(t, os.Symlink(filepath.Join(root, "pkg"), filepath.Join(root, "second")))
		must.NoError(t, os.Symlink("second", filepath.Join(root, "first")))

		data, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "first/a.go")
		must.NoError(t, err)
		test.Eq(t, "package a\n", string(data))
	})

	T.Run("takes a .. after a link from where the link leads", func(t *testing.T) {
		t.Parallel()

		_, root := escapeRepo(t)
		must.NoError(t, os.MkdirAll(filepath.Join(root, "pkg", "deep"), 0o750))
		must.NoError(t, os.Symlink("pkg/deep", filepath.Join(root, "hop")))
		// hop/.. is pkg, not the root: the kernel would read pkg/a.go.
		must.NoError(t, os.Symlink(root+"/hop/../a.go", filepath.Join(root, "link.go")))

		data, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "link.go")
		must.NoError(t, err)
		test.Eq(t, "package a\n", string(data))
	})

	T.Run("refuses a relative link that leaves the root", func(t *testing.T) {
		t.Parallel()

		_, root := escapeRepo(t)
		must.NoError(t, os.Symlink("../secret", filepath.Join(root, "link")))

		_, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "link")
		test.ErrorIs(t, err, ErrEscapesRoot)
	})

	T.Run("refuses a file under a linked directory that leaves the root", func(t *testing.T) {
		t.Parallel()

		parent, root := escapeRepo(t)
		must.NoError(t, os.Symlink(filepath.Join(parent, "outside"), filepath.Join(root, "abs")))
		must.NoError(t, os.Symlink("../outside", filepath.Join(root, "rel")))

		src := NewWorkingTree(nil, nil)

		_, err := src.ReadFile(t.Context(), root, "", "abs/b.go")
		test.ErrorIs(t, err, ErrEscapesRoot)

		_, err = src.ReadFile(t.Context(), root, "", "rel/b.go")
		test.ErrorIs(t, err, ErrEscapesRoot)
	})

	T.Run("refuses a link that points inside only to leave again", func(t *testing.T) {
		t.Parallel()

		parent, root := escapeRepo(t)
		must.NoError(t, os.Symlink("../secret", filepath.Join(root, "out")))
		must.NoError(t, os.Symlink(filepath.Join(parent, "secret"), filepath.Join(root, "out-abs")))
		must.NoError(t, os.Symlink(filepath.Join(root, "out"), filepath.Join(root, "in-then-out")))
		must.NoError(t, os.Symlink(filepath.Join(root, "out-abs"), filepath.Join(root, "in-then-out-abs")))
		must.NoError(t, os.Symlink(root+"/pkg/../../secret", filepath.Join(root, "dots")))

		src := NewWorkingTree(nil, nil)

		for _, name := range []string{"in-then-out", "in-then-out-abs", "dots"} {
			_, err := src.ReadFile(t.Context(), root, "", name)
			test.ErrorIs(t, err, ErrEscapesRoot, test.Sprint(name))
		}
	})

	T.Run("refuses an absolute link to a sibling whose name starts like the root's", func(t *testing.T) {
		t.Parallel()

		parent, root := escapeRepo(t)
		writeFile(t, filepath.Join(parent, "repo-other", "c.go"), "package c\n")
		must.NoError(t, os.Symlink(filepath.Join(parent, "repo-other", "c.go"), filepath.Join(root, "link")))

		_, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "link")
		test.ErrorIs(t, err, ErrEscapesRoot)
	})

	T.Run("reports a link to nothing as missing", func(t *testing.T) {
		t.Parallel()

		_, root := escapeRepo(t)
		must.NoError(t, os.Symlink("nope.go", filepath.Join(root, "rel")))
		must.NoError(t, os.Symlink(filepath.Join(root, "nope.go"), filepath.Join(root, "abs")))

		src := NewWorkingTree(nil, nil)

		_, err := src.ReadFile(t.Context(), root, "", "rel")
		test.ErrorIs(t, err, ErrNotFound)

		_, err = src.ReadFile(t.Context(), root, "", "abs")
		test.ErrorIs(t, err, ErrNotFound)
	})

	T.Run("gives up on links that go round in a circle", func(t *testing.T) {
		t.Parallel()

		_, root := escapeRepo(t)
		must.NoError(t, os.Symlink(filepath.Join(root, "b"), filepath.Join(root, "a")))
		must.NoError(t, os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "b")))

		_, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), root, "", "a")
		test.Error(t, err)
	})

	T.Run("reports a missing root", func(t *testing.T) {
		t.Parallel()

		_, err := NewWorkingTree(nil, nil).ReadFile(t.Context(), filepath.Join(t.TempDir(), "gone"), "", "a.go")
		test.ErrorIs(t, err, ErrNotFound)
	})
}

func TestWorkingTree_ReadDir_confined(T *testing.T) {
	T.Parallel()

	T.Run("lists a subdirectory, and a link to one", func(t *testing.T) {
		t.Parallel()

		_, root := escapeRepo(t)
		must.NoError(t, os.Symlink("pkg", filepath.Join(root, "rel")))
		must.NoError(t, os.Symlink(filepath.Join(root, "pkg"), filepath.Join(root, "abs")))

		src := NewWorkingTree(nil, nil)

		for _, name := range []string{"pkg", "rel", "abs"} {
			entries, err := src.ReadDir(t.Context(), root, "", name)
			must.NoError(t, err, must.Sprint(name))
			test.Eq(t, []Entry{{Name: "a.go"}}, entries, test.Sprint(name))
		}
	})

	T.Run("reports a missing directory", func(t *testing.T) {
		t.Parallel()

		_, root := escapeRepo(t)

		_, err := NewWorkingTree(nil, nil).ReadDir(t.Context(), root, "", "nope")
		test.ErrorIs(t, err, ErrNotFound)
	})

	T.Run("refuses a directory outside the root", func(t *testing.T) {
		t.Parallel()

		parent, root := escapeRepo(t)
		must.NoError(t, os.Symlink(filepath.Join(parent, "outside"), filepath.Join(root, "abs")))
		must.NoError(t, os.Symlink("../outside", filepath.Join(root, "rel")))

		src := NewWorkingTree(nil, nil)

		for _, name := range []string{"..", "../outside", parent, "abs", "rel"} {
			_, err := src.ReadDir(t.Context(), root, "", name)
			test.ErrorIs(t, err, ErrEscapesRoot, test.Sprint(name))
		}
	})
}

func TestConfine(T *testing.T) {
	T.Parallel()

	T.Run("returns the real path of a file, a directory and the root", func(t *testing.T) {
		t.Parallel()

		parent, root := escapeRepo(t)
		alias := filepath.Join(parent, "alias")
		must.NoError(t, os.Symlink(root, alias))
		must.NoError(t, os.Symlink(filepath.Join(root, "pkg", "a.go"), filepath.Join(root, "link.go")))

		realRoot, err := filepath.EvalSymlinks(root)
		must.NoError(t, err)

		for rel, want := range map[string]string{
			"pkg/a.go": filepath.Join(realRoot, "pkg", "a.go"),
			`pkg\a.go`: filepath.Join(realRoot, "pkg", "a.go"),
			"link.go":  filepath.Join(realRoot, "pkg", "a.go"),
			"pkg":      filepath.Join(realRoot, "pkg"),
			"":         realRoot,
		} {
			got, confineErr := Confine(alias, rel)
			must.NoError(t, confineErr, must.Sprint(rel))
			test.Eq(t, want, got, test.Sprint(rel))
		}
	})

	T.Run("refuses whatever leaves the root", func(t *testing.T) {
		t.Parallel()

		parent, root := escapeRepo(t)
		must.NoError(t, os.Symlink(filepath.Join(parent, "secret"), filepath.Join(root, "abs")))
		must.NoError(t, os.Symlink("../secret", filepath.Join(root, "rel")))
		must.NoError(t, os.Symlink("../outside", filepath.Join(root, "dir")))

		for _, rel := range []string{"../secret", "pkg/../../secret", filepath.Join(parent, "secret"), "abs", "rel", "dir/b.go"} {
			_, err := Confine(root, rel)
			test.ErrorIs(t, err, ErrEscapesRoot, test.Sprint(rel))
		}
	})

	T.Run("reports what isn't there", func(t *testing.T) {
		t.Parallel()

		_, root := escapeRepo(t)

		_, err := Confine(root, "nope.go")
		test.ErrorIs(t, err, ErrNotFound)

		_, err = Confine(filepath.Join(root, "gone"), "a.go")
		test.ErrorIs(t, err, ErrNotFound)
	})
}

func TestMemory(T *testing.T) {
	T.Parallel()

	T.Run("behaves like a file source", func(t *testing.T) {
		t.Parallel()

		src := Memory{
			Key("/r", "", "pkg/a.go"):     []byte("a"),
			Key("/r", "", "pkg/sub/b.go"): []byte("b"),
			Key("/r", "", "top.go"):       []byte("t"),
		}

		data, err := src.ReadFile(t.Context(), "/r", "", "pkg/a.go")
		must.NoError(t, err)
		test.Eq(t, "a", string(data))

		_, err = src.ReadFile(t.Context(), "/r", "", "pkg")
		test.ErrorIs(t, err, ErrIsDirectory)

		_, err = src.ReadFile(t.Context(), "/r", "", "../x")
		test.ErrorIs(t, err, ErrEscapesRoot)

		_, err = src.ReadFile(t.Context(), "/r", "main", "pkg/a.go")
		test.ErrorIs(t, err, ErrNotFound)

		entries, err := src.ReadDir(t.Context(), "/r", "", "pkg")
		must.NoError(t, err)
		test.Eq(t, []Entry{{Name: "sub", IsDir: true}, {Name: "a.go"}}, entries)

		entries, err = src.ReadDir(t.Context(), "/r", "", "")
		must.NoError(t, err)
		test.Eq(t, []Entry{{Name: "pkg", IsDir: true}, {Name: "top.go"}}, entries)
	})
}
