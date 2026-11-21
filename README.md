# socialize

Turn existing material into a connected, long-running social content series.
Socialize is planned as a configuration-driven CLI that analyzes source
material, generates an editable publishing plan, and publishes due posts to
configured channels. The first use case is LinkedIn content for Pixboost, with
YouTube transcripts as a potential source; the tool is not limited to technical
content.

**Status:** Planning. The commands and configuration below describe the intended
interface and are not implemented yet.

## Website context experiment

This branch contains a Go experiment that crawls `https://pixboost.com/` and
`https://help.pixboost.com/`, extracts readable page text with source URLs,
and optionally uses Vertex AI's model-specific `countTokens` API. It does not
generate posts. Go 1.24 or newer is required.

```sh
# Inspect the corpus without using Google Cloud:
go run ./cmd/website-context -crawl-only -output pixboost-corpus.txt

# Or count it using Vertex AI and Application Default Credentials:
gcloud auth application-default login
go run ./cmd/website-context \
  -project YOUR_PROJECT_ID -location global -model YOUR_GEMINI_MODEL \
  -context-window YOUR_MODEL_CONTEXT_TOKENS -reserve YOUR_RESERVED_TOKENS \
  -output pixboost-counted-corpus.txt
```

Enable the Vertex AI API and select a model, region, and context limit available
to your project. The tool sends the entire extracted corpus to Vertex AI for
token counting; this may have provider-specific limits and costs. The corpus
file is created with restricted permissions and is never overwritten; choose a
new output name for each run. It may contain sensitive website content.

The default cap is 500 URLs across both sites; change it with `-max-pages`.
The crawler follows links only within the two configured origins, respects
robots.txt, limits request rate, and reports blocked pages, non-HTML files,
fallback extraction, errors, and unvisited URLs when the cap is reached.
Failed or capped crawls return a nonzero exit status and the saved corpus is
partial. Blocked pages and non-HTML files are skipped. The crawler does not
execute JavaScript, and cannot discover unlinked or login-protected content.
Readability extraction is heuristic: inspect the corpus for missing content.

The count includes page URLs, titles, and extracted text as written to the
corpus, **not** a complete future generation prompt. `-reserve` is an explicit
allowance for instructions and generated output; the tool compares source
tokens plus that allowance against the user-supplied window, and exits nonzero
if it exceeds it. This conservative comparison does not verify the model's
actual input/output limits or prove a 52-post generation will work. Crawl
completeness, extraction quality, prompt overhead, API request limits, output
limits, and generation quality still need to be tested.

## Intended workflow

1. Configure the project, sources, audience, channel, and posting cadence.
2. Run `socialize plan` to create a series of connected, source-grounded drafts
   and assign publication dates. Review and edit the resulting plan.
3. Run `socialize publish` on a recurring schedule. It publishes only eligible,
   unpublished posts whose publication date has arrived, then records the
   result in the plan.

For example, a 26-week plan with two posts per week would contain approximately
52 posts. Rather than producing isolated summaries, the series should develop
themes over time, connect related posts, and link back to relevant sources.

### Preview

`socialize plan --dry-run` should generate a small sample of undated drafts for
review, without scheduling or publishing anything. This is a real generation
run: it may read sources, make network and AI-provider calls, incur costs, and
save a local preview. It must not change the production plan.

### Illustrative configuration

The schema and command flags are provisional:

```yaml
project: Pixboost

sources:
  - type: files
    path: ./sources
  - type: youtube_transcripts
    path: ./transcripts

channels:
  linkedin:
    audience: People interested in faster, better-performing websites
    tone: helpful, approachable
    schedule:
      start: "2027-01-04"
      timezone: Europe/London
      days: [monday, thursday]
      time: "09:00"
      weeks: 26

dry_run:
  sample_size: 3
```

```sh
socialize plan --config config.yaml --dry-run
socialize plan --config config.yaml
socialize publish --plan plan.yaml
```

An illustrative entry in the editable plan:

```yaml
posts:
  - id: website-speed-01
    channel: linkedin
    publish_date: "2027-01-04T09:00:00+00:00"
    status: planned
    content: |
      Your LinkedIn post goes here.
    sources:
      - https://example.com/blog/website-speed
```

After a confirmed publication, the plan should record `published` status, the
actual publication time, and the platform's post identifier. Publication
failures must remain visible; ambiguous outcomes need reconciliation rather than
blind retries that could create duplicates.

## Implementation plan

- [ ] Define and validate the project configuration and editable plan formats,
      including stable post IDs, source references, channel settings, time zones,
      publication state, and relationships between posts.
- [ ] Ingest local text, Markdown, source code, and transcript files; support
      public blog and documentation URLs. Accept existing LinkedIn posts as
      supplied text or files rather than relying on scraping.
- [ ] Analyze sources into themes and claims with traceable references. Flag
      unsupported claims for review, and enable users to exclude source material.
- [ ] Generate a coherent series and calendar from the configured cadence,
      keeping drafts editable and preserving source and cross-post references.
- [ ] Implement dry-run generation of a configurable number of undated sample
      drafts, isolated from the production plan and publication workflow.
- [ ] Implement LinkedIn publishing for due posts using the appropriate API
      permissions. Persist each confirmed result, expose failures, and design
      for concurrent runs and ambiguous API responses to avoid duplicate posts.
- [ ] Support reliable recurring execution through an external scheduler, such
      as cron; document persistent plan storage and operational requirements.
- [ ] Document provider configuration, credentials, data handling, and setup.
      Keep credentials out of configuration and plan files, and clearly explain
      what source content is sent to external providers.
- [ ] Add tests for source handling, plan generation, dry-run isolation,
      scheduling and time zones, publication state, retries, and failure cases.

LinkedIn publishing requires authorization and applicable API permissions;
access may differ for personal profiles and organization pages. LinkedIn does
not provide the scheduling workflow assumed here: a recurring process must run
`publish` when posts are due. YouTube output and additional platforms are future
possibilities, not part of the initial publishing scope.

## License

[GNU General Public License v3.0 only](LICENSE). Commercial use is permitted;
distribution of modified versions is subject to the license's terms.
