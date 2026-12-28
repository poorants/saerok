---
name: saerok
description: >
  Look after the Saerok knowledge base: a shared set of Markdown documents reached
  through the saerok MCP server's brain_* tools, sorted by PARA (projects, areas,
  resources, archives) and linked to each other. Use to save, organize, search or
  move documents; save meeting notes; archive a finished project; bring in a
  repository's scattered notes; connect notes; fix broken links; find orphans;
  review what this session saved; read a document's history; or check the
  connection. Matches intent in any language, for example "문서 정리", "회의록 저장",
  "노트 연결", "링크 점검", "고아 문서", "MOC 업데이트", "새록 검색", "새록에 저장",
  "브레인 검색", "브레인 리뷰", "이 문서 이력", "누가 언제 바꿨어", "새록 연결 확인",
  "organize docs", "save this as a note", "connect notes", "find orphans",
  "search the brain", "document history", "is the brain connected".
---

# Saerok

A session ends; what it learned should not. The measure is not investigating the same question twice.

The documents live in one database, reached only through the `brain_*` tools of the `saerok` MCP server. Never write its documents as files in a repository instead. If the tools are missing or fail, say so: there is no other route, and an answer from somewhere else would be a guess.

## Where a document goes

`<owner>/<repo>/<area>/<name>.md`, in `kebab-case`. A date goes first when the date matters (`2026-03-02-kickoff.md`).

- **owner, repo**: from `git remote get-url origin`, never invented. Ask *which code does this age with?* What goes stale when one repository changes takes that repository. What outlives any one of them (contracts between repositories, conventions, meetings) goes to `<owner>/shared/`. When unsure, take the repository; moving later keeps the links.
- **area**: `projects` for work with an end, `areas` for a lasting responsibility, `resources` for reference, `archives` for what is finished.
- `<owner>/<repo>/README.md` is the hub that links a repository's documents.

An owner the knowledge base does not take is refused. That is a boundary, not an error to work around: tell the person.

## Search

Ask `brain_search` the whole question as a sentence, with `repo` set to the working repository. If the answer is not on the page, ask the **same** question with the tier that `next` names before rephrasing.

When a document answered, call `brain_feedback` with its path and the question. The next similar question then finds it first. `noise` says it got in the way.

## Save

Do it in the turn where something is decided, verified or solved, not at the end of the session. What no longer holds is replaced, not left beside the new text: the old version stays in the history.

1. Search for the topic first. Extending the document that is there beats a second one.
2. Write plain Markdown from a `#` title, in the words someone would ask with, the conclusion first in each section, identifiers exactly as they are. No front matter. Never the value of a password, key or token: name where it is kept.
3. A new document: `brain_put`. Part of an existing one: `brain_get`, then `brain_patch` with the smallest `section` or `anchor`, `expect` copied from what you read, and `baseSha256`. If it is refused, the document changed: read it again.
4. The `note` says why, like a commit message.
5. Link it where the idea comes up in the text of a related document, with `[[name]]`.

A design or a screen worth going back to: `brain_image` without an id says how to add it. Describe it in the document in the words someone would search with, and say where the original is. Never a picture that shows a password, key or token.

Keep conclusions, decisions with their reasons, traps, and how things are done. Leave out progress reports, small talk, and what the code or its history already says.

## Move, archive, delete

`brain_move`. The old path keeps working. To finish a project, change its area to `archives`. 

`brain_delete` is for a document that should not be there at all: wrong, doubled, or what the person wants gone. It stays in the trash for 90 days, where a person can restore it on the web page. Then fix the links it names. To take something out for good, such as a password, an admin erases it on the web page.

## Links

`brain_integrity` lists three things:

- **broken links**: fix the path, or make it plain text if the target is gone for good.
- **orphans**: nothing links to them. A hub that links every document of its area clears a group at once. A name in backticks is not a link.
- **weak nodes**: only hubs link to them. Search their title and main idea, and weave a `[[link]]` into a document that already talks about it. Another hub line does not help.

Do not force a link between things that are not related. An honest orphan is better.

## Bring in a repository's notes

1. Find `*.md` and `*.txt`, leaving out code documentation, build output, and files such as README and LICENSE.
2. Read each, choose its path, and search for its title: what is already there is a merge.
3. Show a table of source, path and reason, with the unclear ones apart. Go on only after the person agrees.
4. Save each with a note that names its source, then link them and run `brain_integrity`.

Whether the files are then removed from the repository is the person's decision.

## Review

**This session**: list the documents you wrote, from memory, and confirm each with `brain_revisions`. Report new, changed and linked documents, and the result of `brain_integrity`. If nothing was saved, say that in one line.

**All documents**: walk the hubs, look at the age of each document, and suggest what to archive. Move only after the person agrees.

## Reminders

The plugin's hooks speak in every session, in a repository or not: when it opens (search before you answer or grep), when the person says goodbye, and at most every 30 minutes in a long session. They only remind; deciding what is worth keeping is your job, and the best moment to save is when something becomes clear. `SAEROK_CAPTURE_DISABLE=1` turns them off; `SAEROK_CAPTURE_COOLDOWN_MIN`, `SAEROK_CAPTURE_PHRASES` and `SAEROK_CAPTURE_OWNERS` tune them.

## Connection

`claude mcp list` should show `saerok` as connected. On the computer that has the database: `claude mcp add --scope user saerok -- saerok mcp`. On another device of the same Tailscale network, the server's web page shows the command under Connect.
