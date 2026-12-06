package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The dated-comment ratchet.
//
// A comment that carries a date is usually the right thing to write: it says
// *when* something was true, which is the honest way to record a measurement
// or a ruling. The trouble is that it is only ever added. The polish pass
// retires roughly twenty of these a cycle by reading them and asking whether
// the date still earns its place, and the tree adds them faster than that, so
// the sweep was losing by arithmetic and becoming ritual.
//
// This is the coverage-floor pattern applied to prose residue: the count may
// not rise. It is deliberately NOT a ban. A session that has a real reason to
// write a dated comment raises the ceiling in the same diff, which turns an
// invisible drift into one line a reviewer can see and argue with.
//
// **Deciding whether to raise it.** Raise the ceiling when the date is the
// fact -- "measured 2026-09-13", "Aaron ruled on 2026-08-28", "lapsed
// 2026-09-12" -- because a reader who cannot see when it was measured cannot
// tell a fresh number from a rotted one. Do NOT raise it for a date that is
// merely when somebody happened to be typing; that belongs in the commit,
// which already records it, and `git blame` answers it better than a comment
// ever will. If you are raising it by more than two or three in one branch,
// that is the signal to retire some instead.
//
// **Why the counts are pinned here rather than measured by a sweep.** Before
// this test, every session that counted wrote its own regex, and no two
// agreed: one morning's ledger said 183 dated lines in `go/` and 368 in
// `web/src`, while three defensible sweeps of the same tree the same day
// returned 114, 154 and 479 for the first and 340, 410 and 563 for the
// second. A number that changes with the person asking cannot ratchet. So the
// definition lives in code: for Go it is the language's own comment scanner,
// which cannot mistake a URL in a string for a comment; for the frontend it
// is a comment-led line, which is the conservatism described at
// [webCommentLine].

// datedComment is an ISO date anywhere in the comment text. Deliberately not
// anchored: "// superseded 2026-09-06 by ADR 46" and "/* 2026-08-24: */" are
// both the thing being counted.
var datedComment = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)

// webCommentLine matches a line whose first non-space characters open or
// continue a comment. This is the frontend half's one deliberate
// conservatism, and it runs the safe way: a dated comment sitting at the end
// of a line of code is missed, while a date inside a string literal -- a
// Scryfall image URL, an ISO timestamp in a fixture -- can never be counted
// as prose. A guard that miscounts upward gets deleted the first time it
// fails for the wrong reason.
var webCommentLine = regexp.MustCompile(`^\s*(//|/\*|\*)`)

// ceilings is the ratchet itself. Measured 2026-09-13 on the branch that
// walked the volume restore drill. Lower these freely; raising one is a
// decision that belongs in the diff, argued by the doc comment above.
var ceilings = map[string]int{
	"go":      goDatedCommentCeiling,
	"web/src": webDatedCommentCeiling,
}

const (
	// 114 → 117 over 2026-09-13/14, one argued line at a time across three
	// branches: the pool-bloat measurement, the two-days-seventeen-days-apart
	// measurement, and the count of `transform` cards the analyzer was
	// mis-reading. All three are counts taken against a pool that keeps
	// growing, so a reader who cannot see when they were taken cannot tell a
	// live number from a rotted one — which is this file's own test for
	// keeping a date. That is what raising the ceiling is supposed to look
	// like: one line, in the diff, with the reason beside it.
	//
	// **Worth saying plainly, though: that day added three and retired none.**
	// The ratchet is doing its job — every one of those was a visible, argued
	// line rather than drift — but a ceiling that only ever rises is the
	// sweep's arithmetic problem in a new costume. The next Colorless run
	// should spend its slice retiring dated comments rather than counting
	// them, and lower this by more than it raises.
	//
	// 117 → 118 on 2026-09-26, for the pooled compressor in
	// `internal/door/gzip.go`. The date is the fact twice over there: the
	// comment carries the allocation figures the pool exists for (836,848 B
	// per compressed response before, 23,435 after) and the machine they were
	// taken on, and a reader who cannot see when they were measured cannot
	// tell whether the pool still earns its hazard. That file already dates
	// its other measurement — the 2026-08-14 comparison against the edge's
	// own gzip — so the two read as one record rather than as residue. Still
	// the fourth rise with no fall; the note above stands and Colorless owes
	// the sweep.
	//
	// The rise above landed first (#502) and the fall below landed on top of
	// it, so the ceiling is the fall's count plus that one argued rise.
	// **118 → 94: the first fall on this side, and the rule it establishes.**
	// Four rises with no fall is the sweep's arithmetic problem in a new
	// costume, and this const block asked the next Colorless run to retire
	// rather than count. It did: `internal/sim/tier3` -- the Coliseum's
	// reader, deliberately *not* one of the five fingerprinted packages, so no
	// cache key moves -- carried 29 dated lines and 24 of them were a date on
	// one of Aaron's rulings. The sweep's whole rule, now that it has run
	// twice on each side, is one question and three answers:
	//
	//   *Would a fresh session act differently for knowing the day?*
	//
	//   - A **ruling** keeps its argument and loses its date: "(Aaron,
	//     2026-08-26: …)" → "(Aaron: …)". The sentence is the ruling; the day
	//     he said it changes nothing anyone does, and `git blame` has it.
	//   - A **when-it-happened** clause keeps the fact that it happened and
	//     loses the day: "it was live: on 2026-08-31 a game ran fifteen
	//     minutes past its clock" → "it was live: a game ran …". That it was
	//     observed rather than reasoned about is the whole point; the date is
	//     the diary.
	//   - A **validation measurement** keeps the date, because the date is
	//     how a reader chooses between trusting the number and re-measuring
	//     it: five survived here, each a count taken against Forge or the
	//     card pool, both of which move. Strip those dates and the sentences
	//     quietly claim to be current forever.
	//
	// A family re-accumulates: tier3 was swept once on 2026-08-24 and the
	// Coliseum's own fortnight refilled it, which is why the sweep is a
	// standing job rather than a finished one.
	//
	// 94 → 95 on 2026-12-06, for `auth.ErrNoBaseURL` in
	// `internal/auth/invites.go`. The comment carries the window during which
	// the deployed instance mailed every invite and reset link with no host --
	// 2026-08-22 to 2026-12-06 -- and the date is the fact in the one way
	// blame cannot supply: blame on the fix gives the day it ended, and
	// nothing else in the tree records when it began. One line, both dates.
	goDatedCommentCeiling = 95
	// 292 → 259 on the branch that swept the Coliseum board family
	// (`web/src/components/board.tsx`): every date there sat on one of
	// Aaron's rulings, whose argument is the sentence and not the day, so all
	// of them went and no ceiling was raised beside them. This is what the
	// fall side is for -- the test failed on the sweep before this line moved.
	//
	// 259 → 260 on the branch that put a travelling gleam on the button
	// family. The one added line is the ask itself, attributed and dated the
	// way `.btn-accent-vine`'s "(Aaron, 2026-09-07: ...)" three hundred lines
	// above it already is: a quotation whose speaker and day are the fact,
	// because the whole shape of that block -- blood, fire, per-surface
	// materials -- is an answer to it, and a future session weighing whether
	// to change the materials needs to know whose request it is arguing with.
	// The same branch's `.btn-accent-brass` note dates its own walk in prose
	// this guard does not count; it is left as written for the same reason.
	//
	// 260 → 261 on the branch that named the house's lantern brass. The one
	// added line is `.prose-link`'s, and the date is doing the same work a
	// ruling's does: it carries a **count** — twelve inline `--series-1`s in
	// `web/src` on that day — and a count is the one kind of fact in this
	// repo that is explicitly a claim to re-check rather than a fact to
	// inherit (CLAUDE.md says so by name). Undated, the next session reads
	// "twelve" as the number that is true now; dated, it reads it as the
	// number somebody measured, which is what it is. The `--lantern-brass`
	// token's own note dates the sweep in prose this guard does not count.
	//
	// 261 → 265 on the branch that framed the card a hover holds up, lit the
	// row it came out of, and gave the 99's shelves their words. Four lines,
	// and they are the two kinds this comment has already argued for twice:
	//
	//   - **three quotations of one ask**, in the three places that answer it
	//     (`lib/mtg.ts`'s category table, `components/term.tsx`'s mark,
	//     `index.css`'s two new voices) — *"it would be nice if there was help
	//     text for the genres, like interaction"* and *"I would like card
	//     hover previews to also have a border effect"*. A future session
	//     weighing whether to take the ring off a preview, or to drop the help
	//     marks as clutter, is arguing with a request rather than with a taste
	//     call, and whose request and when is the fact;
	//   - **one measurement**, in `CardHover`'s `reachable`: a row in the 99
	//     held no link, no button, no input and no `tabindex` on that day.
	//     That is a count, and a count in this repository is explicitly a
	//     claim to re-check rather than a fact to inherit — dated, the next
	//     session reads it as the number somebody measured, which is what it
	//     is. Undated it would read as a standing claim about a component that
	//     has since been changed by this very branch.
	//
	// 265 → 269 on the branch that set the active commander's border alight
	// and gave lifegain a blessing. All four added lines are the ask itself,
	// quoted, attributed and dated, which is the `.btn-accent-vine` /
	// travelling-gleam precedent two paragraphs up rather than a new habit:
	// this block is one request answered in four places — the fire tokens,
	// the ring, the flame and the plate's name — and a session weighing
	// whether to make the flame quieter, or to drop the warmth on the name,
	// needs to know that "maybe their name too" is a sentence somebody said
	// and not a decision a stylesheet drifted into. The date is what makes
	// the four read as one sitting rather than as four independent tastes.
	//
	// 269 → 270 on the branch that made the 99 zoom under a hand. One line,
	// in `index.css` above `.deck-card-art`, and it is the ask quoted,
	// attributed and dated — *"I would also like a zoom or accordion like
	// effect as you move over them"* — in the precedent of every paragraph
	// above. It earns the date because the row already had a reply Aaron
	// liked, and a session reading a grown row and a shifted list as too much
	// motion needs to know it was asked for, on top of the light, rather than
	// drifted into. (The deck page's own comment on the same change is inside
	// a JSX block this guard's line rule does not count, which is why one
	// request is one line here and not two.)
	webDatedCommentCeiling = 270
)

// slack is the ratchet's give, and it is the difference between a gate and a
// tripwire. A ceiling that must be re-typed every time a branch happens to
// delete a dated comment fails for the wrong reason constantly, and a guard
// that cries wolf gets deleted -- so a tree that has drifted a little under
// its ceiling is simply passing. Only a *material* gain is banked, because
// only a material gain was somebody actually doing the sweep. The rise side
// has no slack at all: one comment over is one comment over.
const slack = 10

func TestDatedCommentsDoNotOutgrowTheirCeiling(t *testing.T) {
	t.Parallel()

	root := repoRoot(t)
	counts := map[string]int{
		"go":      countGoDatedComments(t, filepath.Join(root, "go")),
		"web/src": countWebDatedComments(t, filepath.Join(root, "web", "src")),
	}

	for tree, ceiling := range ceilings {
		got := counts[tree]
		switch {
		case got > ceiling:
			t.Errorf("%s carries %d dated comments outside tests, ceiling is %d.\n"+
				"Either retire %d of them, or -- if the date is the fact rather than "+
				"the day you typed it -- raise the ceiling in this file's const block "+
				"and say why in the commit. The doc comment above argues which.",
				tree, got, ceiling, got-ceiling)
		case got < ceiling-slack:
			t.Errorf("%s carries %d dated comments outside tests, ceiling is %d -- "+
				"lower the ceiling to %d in this file's const block. A ratchet that "+
				"is not tightened when the tree improves has given back the ground "+
				"the sweep just won.", tree, got, ceiling, got)
		case got < ceiling:
			t.Logf("%s is %d under its ceiling of %d; within the slack, so this is "+
				"passing rather than owed. Tighten it when the sweep next banks a "+
				"material gain.", tree, ceiling-got, ceiling)
		}
	}
}

// countGoDatedComments uses the language's own scanner, so a date inside a
// string or an identifier cannot be mistaken for commentary. Test files are
// out of scope: a date in a test is usually naming the day a bug was caught,
// which is evidence rather than residue.
func countGoDatedComments(t *testing.T, dir string) int {
	t.Helper()

	total := 0
	fset := token.NewFileSet()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		for _, group := range file.Comments {
			for _, comment := range group.List {
				for _, line := range strings.Split(comment.Text, "\n") {
					if datedComment.MatchString(line) {
						total++
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", dir, err)
	}
	return total
}

// countWebDatedComments reads lines rather than parsing, because there is no
// TypeScript parser in this module and pulling one in to count comments would
// cost more than the residue does. [webCommentLine] carries the conservatism.
func countWebDatedComments(t *testing.T, dir string) int {
	t.Helper()

	total := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skipDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !webSource(path) {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(body), "\n") {
			if webCommentLine.MatchString(line) && datedComment.MatchString(line) {
				total++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", dir, err)
	}
	return total
}

func skipDir(name string) bool {
	switch name {
	case "testdata", "node_modules", "vendor", ".git":
		return true
	}
	return false
}

// webSource is the frontend's half of "outside tests" -- the same exclusion
// the Go half makes with `_test.go`.
func webSource(path string) bool {
	base := filepath.Base(path)
	switch filepath.Ext(base) {
	case ".ts", ".tsx", ".css":
	default:
		return false
	}
	return !strings.Contains(base, ".test.") && !strings.Contains(base, ".spec.")
}
