package plan

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/primandproper/docent/internal/tour"

	"github.com/shoenig/test"
	"github.com/shoenig/test/must"
)

const base = `package items

func Update(in Item) error {
	tx := begin()
	if err := tx.Save(in); err != nil {
		return err
	}
	return tx.Commit()
}
`

const emit = `diff --git a/items/update.go b/items/update.go
index 1111111..2222222 100644
--- a/items/update.go
+++ b/items/update.go
@@ -5,5 +5,8 @@ func Update(in Item) error {
 	if err := tx.Save(in); err != nil {
 		return err
 	}
-	return tx.Commit()
+	if err := tx.Commit(); err != nil {
+		return err
+	}
+	return publish(in)
 }
diff --git a/events/publisher.go b/events/publisher.go
new file mode 100644
index 0000000..3333333
--- /dev/null
+++ b/events/publisher.go
@@ -0,0 +1,3 @@
+package events
+
+func Publish() {}
diff --git a/items/poll.go b/items/poll.go
deleted file mode 100644
index 4444444..0000000
--- a/items/poll.go
+++ /dev/null
@@ -1,2 +0,0 @@
-package items
-func poll() {}
diff --git a/items/old.go b/items/new.go
similarity index 100%
rename from items/old.go
rename to items/new.go
`

const retry = `--- a/items/update.go
+++ b/items/update.go
@@ -8,5 +8,7 @@
 	if err := tx.Commit(); err != nil {
 		return err
 	}
-	return publish(in)
+	return retry(func() error {
+		return publish(in)
+	})
 }
`

func files() map[string]string {
	return map[string]string{
		"items/update.go": base,
		"items/poll.go":   "package items\nfunc poll() {}\n",
		"items/old.go":    "package items\n",
	}
}

func reader(files map[string]string) Reader {
	return func(_ context.Context, path string) ([]byte, bool, error) {
		content, ok := files[path]
		return []byte(content), ok, nil
	}
}

func parse(t *testing.T, patch string) []FilePatch {
	t.Helper()

	parsed, err := ParsePatch([]byte(patch))
	must.NoError(t, err)

	return parsed
}

func TestParsePatch(T *testing.T) {
	T.Parallel()

	T.Run("reads edits, new files, deletions and renames", func(t *testing.T) {
		t.Parallel()

		parsed := parse(t, emit)
		must.Len(t, 4, parsed)
		test.Eq(t, "items/update.go", parsed[0].Old)
		test.Eq(t, "items/update.go", parsed[0].New)
		test.Eq(t, 5, parsed[0].Hunks[0].OldStart)
		test.Len(t, 9, parsed[0].Hunks[0].Lines)
		test.Eq(t, "", parsed[1].Old)
		test.Eq(t, "events/publisher.go", parsed[1].New)
		test.Eq(t, "items/poll.go", parsed[2].Old)
		test.Eq(t, "", parsed[2].New)
		test.Eq(t, "items/old.go", parsed[3].Old)
		test.Eq(t, "items/new.go", parsed[3].New)
		test.Len(t, 0, parsed[3].Hunks)
	})

	T.Run("reads a plain unified diff", func(t *testing.T) {
		t.Parallel()

		parsed := parse(t, retry)
		must.Len(t, 1, parsed)
		test.Eq(t, "items/update.go", parsed[0].New)
	})

	T.Run("refuses what it can't read", func(t *testing.T) {
		t.Parallel()

		for name, patch := range map[string]string{
			"prose":         "make it better\n",
			"binary":        "diff --git a/x.png b/x.png\nBinary files a/x.png and b/x.png differ\n",
			"short hunk":    "--- a/x\n+++ b/x\n@@ -1,3 +1,3 @@\n a\n-b\n",
			"quoted path":   "--- \"a/x y\"\n+++ \"b/x y\"\n@@ -1 +1 @@\n-a\n+b\n",
			"orphaned hunk": "@@ -1 +1 @@\n-a\n+b\n",
		} {
			_, err := ParsePatch([]byte(patch))
			test.ErrorIs(t, err, ErrPatchInvalid, test.Sprint(name))
		}
	})
}

func TestApply(T *testing.T) {
	T.Parallel()

	T.Run("applies where the hunk says", func(t *testing.T) {
		t.Parallel()

		after, segments, err := Apply("update.go", Lines([]byte(base)), parse(t, emit)[0].Hunks)
		must.NoError(t, err)
		test.StrContains(t, string(Text(after)), "\treturn publish(in)\n}\n")
		must.Len(t, 1, segments)
		test.Eq(t, []string{"\treturn tx.Commit()"}, segments[0].Removed)
		test.Len(t, 4, segments[0].Added)
		test.Eq(t, 7, segments[0].Before)
		test.Eq(t, 7, segments[0].After)
	})

	T.Run("follows a hunk that code above it moved", func(t *testing.T) {
		t.Parallel()

		moved := strings.Replace(base, "package items\n", "package items\n\n// One.\n// Two.\n", 1)

		after, segments, err := Apply("update.go", Lines([]byte(moved)), parse(t, emit)[0].Hunks)
		must.NoError(t, err)
		test.StrContains(t, string(Text(after)), "// Two.\n")
		test.Eq(t, 10, segments[0].Before)
	})

	T.Run("refuses a hunk whose lines changed", func(t *testing.T) {
		t.Parallel()

		changed := strings.Replace(base, "tx.Commit()", "tx.CommitNow()", 1)

		_, _, err := Apply("update.go", Lines([]byte(changed)), parse(t, emit)[0].Hunks)

		var conflict *ConflictError
		must.True(t, errors.As(err, &conflict))
		test.StrContains(t, conflict.Reason, "line 8")
	})
}

func TestOrder(T *testing.T) {
	T.Parallel()

	changes := []tour.Change{
		{Name: "retry", Repo: "api", DependsOn: []string{"emit", "consume"}},
		{Name: "emit", Repo: "api"},
		{Name: "consume", Repo: "worker", DependsOn: []string{"emit"}},
		{Name: "a", Repo: "api", DependsOn: []string{"b"}},
		{Name: "b", Repo: "api", DependsOn: []string{"a"}},
	}

	T.Run("lists the changes under one, in its repo, earliest first", func(t *testing.T) {
		t.Parallel()

		order, err := Order(changes, "retry")
		must.NoError(t, err)
		test.Eq(t, []string{"emit", "retry"}, order)
		test.True(t, Under(changes, "retry", "emit"))
		test.False(t, Under(changes, "emit", "retry"))
	})

	T.Run("refuses a loop", func(t *testing.T) {
		t.Parallel()

		_, err := Order(changes, "a")
		test.ErrorIs(t, err, ErrCycle)
	})
}

func TestBuild(T *testing.T) {
	T.Parallel()

	T.Run("lays one change over another", func(t *testing.T) {
		t.Parallel()

		layers := []Layer{{Change: "emit", Files: parse(t, emit)}, {Change: "retry", Files: parse(t, retry)}}

		state, err := Build(t.Context(), layers, reader(files()))
		must.NoError(t, err)

		update := state.Files["items/update.go"]
		must.NotNil(t, update)
		test.StrContains(t, string(Text(update.Before)), "\treturn publish(in)\n")
		test.StrContains(t, string(Text(update.After)), "\treturn retry(func() error {\n")
		test.Len(t, 1, update.Segments)

		// What only the change underneath touched is there, without edits.
		publisher := state.Files["events/publisher.go"]
		must.NotNil(t, publisher)
		test.True(t, publisher.AfterExists)
		test.Len(t, 0, publisher.Segments)
		test.False(t, state.Files["items/poll.go"].AfterExists)
	})

	T.Run("records what a change creates, deletes and renames", func(t *testing.T) {
		t.Parallel()

		state, err := Build(t.Context(), []Layer{{Change: "emit", Files: parse(t, emit)}}, reader(files()))
		must.NoError(t, err)

		test.False(t, state.Files["events/publisher.go"].BeforeExists)
		test.Len(t, 3, state.Files["events/publisher.go"].After)
		test.True(t, state.Files["items/poll.go"].BeforeExists)
		test.False(t, state.Files["items/poll.go"].AfterExists)
		test.Eq(t, "items/old.go", state.Files["items/new.go"].From)
		test.False(t, state.Files["items/old.go"].AfterExists)
	})

	T.Run("names the change that doesn't apply", func(t *testing.T) {
		t.Parallel()

		// retry is written against emit; without it, its context isn't there.
		_, err := Build(t.Context(), []Layer{{Change: "retry", Files: parse(t, retry)}}, reader(files()))

		var conflict *ConflictError
		must.True(t, errors.As(err, &conflict))
		test.Eq(t, "retry", conflict.Change)
		test.Eq(t, "items/update.go", conflict.File)
	})

	T.Run("refuses to create a file that exists", func(t *testing.T) {
		t.Parallel()

		existing := files()
		existing["events/publisher.go"] = "package events\n"

		_, err := Build(t.Context(), []Layer{{Change: "emit", Files: parse(t, emit)}}, reader(existing))

		var conflict *ConflictError
		must.True(t, errors.As(err, &conflict))
		test.StrContains(t, conflict.Reason, "already exists")
	})
}
