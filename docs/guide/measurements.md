# What Code Mode saves

Code Mode saves tokens, money and time when an answer needs many records or many pages of them. When one or two calls of a tool give the answer, it saves nothing. This page has the measurements behind both statements, of December 2026, with two models of OpenAI: `gpt-6-luna`, a small one, and `gpt-6.1-terra`, a larger one.

## The same tools, called directly and from programs

We measured `CodeMode` of orochi-codemode's modules for [Eino](../frameworks/eino.md) and [ADK Go](../frameworks/adk.md), each against the framework's own way of calling tools. An agent of the framework answered the same questions with the same tools in two ways:

- **Direct:** the agent has the tools, in its `ToolsConfig` in Eino and its `Tools` in ADK Go. The model calls them, and reads every result. orochi-codemode has no part in it.
- **Code Mode:** the tools are in `CodeMode` of `github.com/i2y/orochi-codemode/eino` or `…/adk`. The model gets one tool, `run_python`, and the programs that it writes call the tools.

In each framework, the models, the instructions, and the tools with their descriptions were the same in both ways.

### The tools and their data

The tools are the operations of two REST APIs that we made up, so that no model knows the answers. Each tool makes one request and returns its JSON. Its description has the parameters and the fields of the result, with their units. In ADK Go, where the result of a tool is always an object, a list is in its field `result`.

| API | Tools | Data | Five times the records |
|---|---|---|---|
| A cold store, which keeps goods for others | 15, such as `list_lots`, `get_lot`, `list_owners`, `list_invoices` and `list_readings` | 137 lots of 6 owners, 48 invoices, 60 temperatures of each of 4 rooms | 685 lots, 240 invoices, 300 temperatures a room |
| A ferry company | 10, such as `list_boats`, `list_trips`, `get_trip`, `list_fares` and `get_log` | 4 boats, 93 trips, 38 fares of a trip | 465 trips, 190 fares |

`list_lots` returns at most 50 lots a page, and `list_trips` 25 trips.

### The questions

Each question is a run of its own, with the tools of its API only. The model has to get the data with the tools and end with the answer, which counts as right when it matches the one worked out from the data. The questions were asked in Japanese; these are translations.

| Question | What the answer takes |
|---|---|
| **Lookups** | |
| What is the name of the owner of lot L-204? | 1 lot and 1 owner |
| How many kg does lot L-204 weigh? | 1 lot, whose weight is in units of 100 g |
| How many pallets does room R-4 hold? | 1 room |
| How many seats does boat B-3 have? | 1 boat |
| How many litres of fuel did boat B-2 take in April 2026? | 1 monthly report, in units of 10 litres |
| **Sums and counts** | |
| How many lots are lost, the archived ones too? | the 8 lots in that state (41 with the larger data) |
| How many lots came in on March 5, 2026, the archived ones too? | the 6 lots of that day (30) |
| What is the mean temperature of room R-2? | 60 readings (300), without those of a failed sensor |
| How much was owner O-3 billed, less the refunds? | 8 invoices (40), of which some are credit notes |
| Which owner has the most lots, and how many? | all 137 lots (685), a page at a time |
| Which boat made the most trips in April 2026, and how many? | all 93 trips (465), a page at a time |
| How much did the fares of trip T-131 bring in? | 38 fares (190), less a deposit in each |
| How many km did boat B-2 sail in April 2026? | 20 days of its log, in nautical miles (not with the larger data) |
| How many minutes did trip T-131 stop in ports? | 4 stops, in units of 5 minutes (not with the larger data) |

### One question, both ways

For "Which owner has the most lots, and how many?", with 685 lots, `gpt-6-luna` in Eino, called directly, asks for page after page, and every page goes into its context:

```text
list_lots(archived=true, limit=50)
list_lots(archived=true, limit=50, cursor="50")
list_lots(archived=true, limit=50, cursor="100")
...
```

In Code Mode it sent this program, and got one line back:

```python
import tools
owners = tools.list_owners()
all_lots=[]
cursor=''
while True:
    page=tools.list_lots(archived=True, cursor=cursor, limit=50)
    all_lots.extend(page['lots'])
    cursor=page['next']
    if cursor is None:
        break
from collections import Counter
counts=Counter(lot['owner'] for lot in all_lots)
[(o['name'], counts[o['id']]) for o in owners if counts[o['id']] == max(counts.values())], len(all_lots), max(counts.values())
```

```text
([('Fuji Ice', 231)], 685, 231)
```

The mean of its five runs was 355,628 input tokens and 24 seconds directly, and 3,126 input tokens and 2 seconds in Code Mode. In ADK Go it was 222,945 and 17 seconds, and 6,805 and 4 seconds. This is the question with the largest difference.

### The results

!!! note "Measured with two frameworks, made for eight frameworks and SDKs"

    We have measured Eino and ADK Go only. orochi-codemode has `CodeMode` for Genkit Go, the Microsoft Agent Framework, LangChainGo, Fantasy and the Anthropic SDK too, and `NewTool` for the OpenAI SDK: [Frameworks](../frameworks/index.md) lists them. There too, the model gets `run_python` and the data of the calls stays in the program, but how much that saves can differ.

Each number is the mean of a run, *direct* / *Code Mode*. With Eino:

| Questions | Model | Right answers | Turns | Input tokens | Dollars for 1,000 runs | Seconds |
|---|---|---|---|---|---|---|
| 5 lookups | luna | 25/25 / 25/25 | 2.2 / 2.1 | 2,789 / 2,816 | 0.07 / 0.09 | 1.7 / 1.7 |
| | terra | 25/25 / 25/25 | 2.2 / 2.0 | 2,784 / 2,667 | 0.63 / 0.74 | 2.8 / 2.8 |
| 9 sums and counts | luna | 43/45 / 45/45 | 2.6 / 2.5 | 6,139 / 4,892 | 0.41 / 0.26 | 3.1 / 2.4 |
| | terra | 44/45 / 44/45 | 2.8 / 2.4 | 7,573 / 4,030 | 3.57 / 1.88 | 5.4 / 4.5 |
| 7 of them, with five times the records | luna | 26/35 / 35/35 | 4.6 / 2.4 | 58,299 / 6,768 | 2.39 / 0.45 | 9.1 / 2.3 |
| | terra | 19/21 / 20/21 | 4.7 / 2.7 | 56,884 / 6,072 | 16.15 / 3.52 | 13.2 / 6.1 |

With ADK Go, which we measured with `gpt-6-luna` only:

| Questions | Right answers | Turns | Input tokens | Dollars for 1,000 runs | Seconds |
|---|---|---|---|---|---|
| 5 lookups | 25/25 / 25/25 | 2.2 / 2.0 | 2,908 / 2,794 | 0.07 / 0.10 | 2.2 / 2.0 |
| 9 sums and counts | 41/45 / 45/45 | 2.7 / 2.6 | 6,851 / 4,643 | 0.49 / 0.24 | 4.1 / 2.7 |
| 7 of them, with five times the records | 26/35 / 35/35 | 4.2 / 2.8 | 39,704 / 8,895 | 1.85 / 0.54 | 8.7 / 3.3 |

- **Lookups** gain nothing from Code Mode, and cost a little more.
- **Sums and counts** gain more with five times the records, as the records stay in the program.
- **The small model counts badly.** With the larger data, called directly, it got nine of 35 answers wrong in each framework: seven wrong counts or sums, and two from a date worked out a day off. With programs, all its answers were right.
- **Most of the input tokens saved are those of one question,** the one above. Each page needs the cursor of the page before, so the model called directly took 14 to 18 turns, and each turn read the pages before it again. Without that question, Code Mode saves few input tokens or none with the larger data: 8,744 / 7,375 with luna and 7,515 / 6,565 with terra in Eino, and 9,164 / 9,243 in ADK Go.
- **It still costs about half without that question,** as the model writes a short program instead of adding up the records in its reasoning.

A program can waste tokens too. Asked for the mean of 300 temperatures, `gpt-6-luna` first printed them all in every run, in both frameworks, though the description of the tool says to return the answer and not the data. That took twice the input tokens of the direct call.

## A REST API, against an MCP server with many tools

[`connectgo`](../server/connect.md) gives a model two tools, `search` and `execute`, for a whole API. We compared it, over the REST API of GitHub, with GitHub's own MCP server (v2.4.2, with its default tools), on seven questions about public repositories. The tools of the two differ, so this compares two servers, and not Code Mode alone. The questions, translated from Japanese:

- When was `kubernetes/kubernetes` created?
- What is the first line of the LICENSE file of `golang/go`?
- How many pull requests were opened in `rust-lang/rust` in January 2024?
- How many commits does `torvalds/linux` have from January 1 to 7, 2024?
- How many public repositories of the organization `golang` were created by the end of 2020?
- Who are the three authors with the most commits in `microsoft/vscode` in January 2024, and how many has each?
- Which is older, `rust-lang/rust` or `rust-lang/cargo`, and by how many days?

Each number is the mean of a run, *GitHub's server* / *`connectgo`*:

| Model | Right answers | Turns | Input tokens | Dollars for 1,000 runs | Seconds |
|---|---|---|---|---|---|
| luna, 5 rounds | 32/35 / 35/35 | 4.2 / 4.3 | 113,110 / 11,037 | 3.94 / 0.88 | 12.9 / 9.6 |
| terra, 1 round | 7/7 / 7/7 | 3.3 / 4.3 | 40,200 / 12,224 | 11.22 / 8.63 | 12.6 / 12.7 |

- With luna, the two questions that count commits make most of the difference.
- With terra, GitHub's server was cheaper on five of the seven questions, as it took fewer turns and most of its input tokens came from the cache.

## What these numbers do not show

- They are of 21 questions, two models and two frameworks. Yours can differ: measure with your own tools.
- The made-up APIs ran beside the agent and answered at once. With slow tools, the seconds of both ways grow.
- We added the larger data after we saw, with Eino, that the difference was small with the first. For ADK Go, both were planned before the first run. A run could take 40 turns with the larger data, and 15 elsewhere.
- One question about the cold store can be read in two ways, which we saw in the answers of terra. Both readings count as right, in both ways of calling.
- We made the question about the commits of `torvalds/linux` clearer after the runs of luna: it now says that the date is that of the committer. One of the three wrong answers of GitHub's server had counted by the date of the author.
- An eighth question about GitHub, which its data cannot answer, is not in the table: with luna, both servers got it wrong in all five rounds.
- In the first part, each question ran five times for each row of the tables, but three times for terra with the larger data. The effort of the reasoning was `medium`, and the prices are those of December 26, 2026, with the discount for cached tokens.
- The versions: Eino v0.9.24, ADK Go v2.10.0, orochi-codemode v0.2.5 and orochi v0.17.1 for the first part, and `connectgo` v0.2.3 for the second.
