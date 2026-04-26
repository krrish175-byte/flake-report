package main

import (
	"encoding/xml"
	"flag"
	"fmt"
	"html/template"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// JUnit structure
type JUnitSuites struct {
	XMLName xml.Name     `xml:"testsuites"`
	Suites  []JUnitSuite `xml:"testsuite"`
}

type JUnitSuite struct {
	XMLName   xml.Name    `xml:"testsuite"`
	Name      string      `xml:"name,attr"`
	Tests     int         `xml:"tests,attr"`
	Failures  int         `xml:"failures,attr"`
	Errors    int         `xml:"errors,attr"`
	Time      float64     `xml:"time,attr"`
	Timestamp string      `xml:"timestamp,attr"`
	TestCases []JUnitCase `xml:"testcase"`
}

type JUnitCase struct {
	Name      string         `xml:"name,attr"`
	Classname string         `xml:"classname,attr"`
	Time      float64        `xml:"time,attr"`
	Failures  []JUnitFailure `xml:"failure"`
	Errors    []JUnitError   `xml:"error"`
}

type JUnitFailure struct {
	Message string `xml:",chardata"`
}

type JUnitError struct {
	Message string `xml:",chardata"`
}

// Stats structures
type ReportData struct {
	ToolName      string
	Timestamp     string
	RunsCount     int
	TotalSuites   int
	FlakySuites   int
	FlakyTests    int
	Suites        []*SuiteStats
}

type SuiteStats struct {
	Name      string
	Score     float64
	Status    string // HIGH, FLAKY, STABLE
	Tests     map[string]*TestStats
	TestList  []*TestStats // Sorted for template
}

type TestStats struct {
	Name     string
	Score    float64
	Failures int
	Runs     int
	TotalTime float64
}

func main() {
	dirFlag := flag.String("dir", ".", "Directory of JUnit XML files")
	outFlag := flag.String("out", "", "Output HTML path (default: stdout)")
	minScoreFlag := flag.Float64("min-score", 0, "Only include suites with score >= value")
	flag.Parse()

	files, err := discoverXMLFiles(*dirFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error discovering files: %v\n", err)
		os.Exit(1)
	}

	if len(files) == 0 {
		fmt.Fprintf(os.Stderr, "No JUnit XML files found in %s\n", *dirFlag)
		os.Exit(0)
	}

	// Sort files by mod time descending
	sort.Slice(files, func(i, j int) bool {
		return files[i].modTime.After(files[j].modTime)
	})

	suitesMap := make(map[string]*SuiteStats)
	flakyTestsGlobal := make(map[string]bool)

	for i, f := range files {
		weight := math.Pow(0.6, float64(i))
		parsedSuites, err := parseJUnit(f.path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Warning: skip file %s: %v\n", f.path, err)
			continue
		}

		for _, s := range parsedSuites {
			suite, ok := suitesMap[s.Name]
			if !ok {
				suite = &SuiteStats{
					Name:  s.Name,
					Tests: make(map[string]*TestStats),
				}
				suitesMap[s.Name] = suite
			}

			suiteScoreIncrement := 0.0
			for _, tc := range s.TestCases {
				testId := s.Name + "@@" + tc.Name
				ts, ok := suite.Tests[tc.Name]
				if !ok {
					ts = &TestStats{Name: tc.Name}
					suite.Tests[tc.Name] = ts
				}

				ts.Runs++
				ts.TotalTime += tc.Time
				if len(tc.Failures) > 0 || len(tc.Errors) > 0 {
					ts.Failures++
					ts.Score += weight
					suiteScoreIncrement += weight
					flakyTestsGlobal[testId] = true
				}
			}
			suite.Score += suiteScoreIncrement
		}
	}

	// Post-process suites
	var finalSuites []*SuiteStats
	flakySuitesCount := 0
	for _, s := range suitesMap {
		if s.Score < *minScoreFlag {
			continue
		}

		if s.Score > 2 {
			s.Status = "HIGH"
		} else if s.Score > 0 {
			s.Status = "FLAKY"
		} else {
			s.Status = "STABLE"
		}

		if s.Score > 0 {
			flakySuitesCount++
		}

		for _, ts := range s.Tests {
			s.TestList = append(s.TestList, ts)
		}
		sort.Slice(s.TestList, func(i, j int) bool {
			if s.TestList[i].Score != s.TestList[j].Score {
				return s.TestList[i].Score > s.TestList[j].Score
			}
			return s.TestList[i].Name < s.TestList[j].Name
		})

		finalSuites = append(finalSuites, s)
	}

	sort.Slice(finalSuites, func(i, j int) bool {
		if finalSuites[i].Score != finalSuites[j].Score {
			return finalSuites[i].Score > finalSuites[j].Score
		}
		return finalSuites[i].Name < finalSuites[j].Name
	})

	data := ReportData{
		ToolName:    "flake-report",
		Timestamp:   time.Now().Format(time.RFC1123),
		RunsCount:   len(files),
		TotalSuites: len(suitesMap),
		FlakySuites: flakySuitesCount,
		FlakyTests:  len(flakyTestsGlobal),
		Suites:      finalSuites,
	}

	var out io.Writer = os.Stdout
	if *outFlag != "" {
		f, err := os.Create(*outFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error creating output file: %v\n", err)
			os.Exit(1)
		}
		defer f.Close()
		out = f
	}

	tmpl, err := template.New("report").Funcs(template.FuncMap{
		"multiply": func(a, b float64) float64 { return a * b },
		"divide":   func(a, b float64) float64 { return a / b },
		"float64":  func(a int) float64 { return float64(a) },
		"min":      func(a, b float64) float64 { if a < b { return a }; return b },
	}).Parse(htmlTemplate)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error parsing template: %v\n", err)
		os.Exit(1)
	}

	err = tmpl.Execute(out, data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error executing template: %v\n", err)
		os.Exit(1)
	}

	outputName := *outFlag
	if outputName == "" {
		outputName = "stdout"
	}
	fmt.Fprintf(os.Stderr, "flake-report: wrote %d suites (%d flaky) to %s\n", len(finalSuites), flakySuitesCount, outputName)
}

type fileInfo struct {
	path    string
	modTime time.Time
}

func discoverXMLFiles(dir string) ([]fileInfo, error) {
	var files []fileInfo
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // Skip errors
		}
		if !info.IsDir() && filepath.Ext(path) == ".xml" {
			files = append(files, fileInfo{path: path, modTime: info.ModTime()})
		}
		return nil
	})
	return files, err
}

func parseJUnit(path string) ([]JUnitSuite, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// Try to parse as <testsuites>
	var suites JUnitSuites
	decoder := xml.NewDecoder(f)
	err = decoder.Decode(&suites)
	if err == nil && len(suites.Suites) > 0 {
		return suites.Suites, nil
	}

	// Seek back and try to parse as bare <testsuite>
	f.Seek(0, 0)
	var singleSuite JUnitSuite
	decoder = xml.NewDecoder(f)
	err = decoder.Decode(&singleSuite)
	if err == nil && singleSuite.Name != "" {
		return []JUnitSuite{singleSuite}, nil
	}

	return nil, fmt.Errorf("could not parse as <testsuites> or bare <testsuite>")
}

const htmlTemplate = `
<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1.0">
    <title>{{.ToolName}}</title>
    <style>
        :root {
            --green: #0f7d5a;
            --red: #dc2626;
            --amber: #d97706;
            --bg: #f9fafb;
            --white: #ffffff;
            --border: #e5e7eb;
            --ink: #1a1a1a;
            --muted: #6b7280;
            --shadow: 0 4px 6px -1px rgb(0 0 0 / 0.1), 0 2px 4px -2px rgb(0 0 0 / 0.1);
        }

        * { box-sizing: border-box; }
        body {
            font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Helvetica, Arial, sans-serif;
            background-color: var(--bg);
            color: var(--ink);
            line-height: 1.5;
            margin: 0;
            padding: 0;
        }

        header {
            position: sticky;
            top: 0;
            background: rgba(255, 255, 255, 0.8);
            backdrop-filter: blur(8px);
            border-bottom: 1px solid var(--border);
            padding: 1rem 2rem;
            display: flex;
            justify-content: space-between;
            align-items: center;
            z-index: 100;
        }

        header h1 { margin: 0; font-size: 1.5rem; color: var(--green); }
        .header-meta { font-size: 0.875rem; color: var(--muted); text-align: right; }

        main { max-width: 1200px; margin: 2rem auto; padding: 0 1rem; }

        .stats-grid {
            display: grid;
            grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
            gap: 1.5rem;
            margin-bottom: 2rem;
        }

        .stat-card {
            background: var(--white);
            padding: 1.5rem;
            border-radius: 0.75rem;
            border: 1px solid var(--border);
            box-shadow: var(--shadow);
            text-align: center;
        }
        .stat-value { font-size: 2rem; font-weight: 700; color: var(--green); display: block; }
        .stat-label { font-size: 0.875rem; color: var(--muted); text-transform: uppercase; letter-spacing: 0.05em; }

        .info-box {
            background: #f0fdf4;
            border: 1px solid #bbf7d0;
            padding: 1rem 1.5rem;
            border-radius: 0.5rem;
            margin-bottom: 2rem;
            color: var(--green);
        }
        .info-box code { font-weight: 700; background: #dcfce7; padding: 0.2rem 0.4rem; border-radius: 0.25rem; }

        .controls {
            display: flex;
            gap: 1.5rem;
            align-items: center;
            margin-bottom: 2rem;
            background: var(--white);
            padding: 1rem;
            border-radius: 0.5rem;
            border: 1px solid var(--border);
        }
        .controls input[type="text"] {
            flex-grow: 1;
            padding: 0.5rem 1rem;
            border: 1px solid var(--border);
            border-radius: 0.375rem;
            font-size: 1rem;
        }
        .controls label { display: flex; align-items: center; gap: 0.5rem; cursor: pointer; user-select: none; }

        .suite-card {
            background: var(--white);
            border: 1px solid var(--border);
            border-radius: 0.75rem;
            margin-bottom: 1rem;
            overflow: hidden;
            box-shadow: 0 1px 3px 0 rgb(0 0 0 / 0.1);
        }

        .suite-header {
            padding: 1rem 1.5rem;
            background: #fff;
            display: flex;
            justify-content: space-between;
            align-items: center;
            cursor: pointer;
            transition: background 0.2s;
        }
        .suite-header:hover { background: #f9fafb; }
        .suite-name { font-weight: 600; font-size: 1.125rem; }

        .suite-meta { display: flex; align-items: center; gap: 1rem; }
        .badge {
            padding: 0.25rem 0.75rem;
            border-radius: 9999px;
            font-size: 0.75rem;
            font-weight: 700;
        }
        .badge-HIGH { background: #fee2e2; color: var(--red); }
        .badge-FLAKY { background: #fef3c7; color: var(--amber); }
        .badge-STABLE { background: #d1fae5; color: var(--green); }
        .suite-score { font-family: monospace; font-weight: 700; color: var(--muted); }

        .suite-content { padding: 0 1.5rem 1.5rem 1.5rem; border-top: 1px solid var(--border); display: none; }
        .suite-card.expanded .suite-content { display: block; }

        table { width: 100%; border-collapse: collapse; margin-top: 1rem; font-size: 0.875rem; }
        th { text-align: left; padding: 0.75rem; border-bottom: 2px solid var(--border); color: var(--muted); cursor: pointer; user-select: none; }
        th:hover { color: var(--ink); }
        td { padding: 0.75rem; border-bottom: 1px solid var(--border); }

        .test-name { font-family: monospace; font-size: 0.8rem; word-break: break-all; }
        
        .score-cell { display: flex; align-items: center; gap: 0.5rem; min-width: 120px; }
        .progress-bg { background: #e5e7eb; height: 0.5rem; width: 60px; border-radius: 9999px; overflow: hidden; }
        .progress-fill { background: var(--green); height: 100%; border-radius: 9999px; }

        .fail-red { color: var(--red); font-weight: 700; }
        .fail-amber { color: var(--amber); font-weight: 700; }

        .hidden { display: none !important; }
    </style>
</head>
<body>
    <header>
        <h1>{{.ToolName}}</h1>
        <div class="header-meta">
            Generated: {{.Timestamp}}<br>
            Analyzed <strong>{{.RunsCount}}</strong> runs
        </div>
    </header>

    <main>
        <div class="stats-grid">
            <div class="stat-card">
                <span class="stat-label">Total Suites</span>
                <span class="stat-value">{{.TotalSuites}}</span>
            </div>
            <div class="stat-card">
                <span class="stat-label">Flaky Suites</span>
                <span class="stat-value">{{.FlakySuites}}</span>
            </div>
            <div class="stat-card">
                <span class="stat-label">Flaky Tests</span>
                <span class="stat-value">{{.FlakyTests}}</span>
            </div>
            <div class="stat-card">
                <span class="stat-label">Runs Analysed</span>
                <span class="stat-value">{{.RunsCount}}</span>
            </div>
        </div>

        <div class="info-box">
            Flakiness Score Equation: <code>score = Σ over all runs (failure_count × 0.6 ^ run_index)</code>
        </div>

        <div class="controls">
            <input type="text" id="search" placeholder="Filter suites and tests..." autocomplete="off">
            <label>
                <input type="checkbox" id="flakyOnly" checked>
                Flaky only
            </label>
        </div>

        <div id="suites">
            {{range .Suites}}
            <div class="suite-card {{if eq .Status "STABLE"}}stable-suite{{else}}expanded{{end}}" data-name="{{.Name}}" data-score="{{.Score}}">
                <div class="suite-header" onclick="this.parentElement.classList.toggle('expanded')">
                    <span class="suite-name">{{.Name}}</span>
                    <div class="suite-meta">
                        <span class="badge badge-{{.Status}}">{{.Status}}</span>
                        <span class="suite-score">{{printf "%.4f" .Score}}</span>
                    </div>
                </div>
                <div class="suite-content">
                    <table class="sortable">
                        <thead>
                            <tr>
                                <th data-sort="string">Test Name</th>
                                <th data-sort="float">Score</th>
                                <th data-sort="int">Failures</th>
                                <th data-sort="int">Runs</th>
                                <th data-sort="float">Avg Time(s)</th>
                            </tr>
                        </thead>
                        <tbody>
                            {{range .TestList}}
                            <tr class="test-row" data-name="{{.Name}}">
                                <td class="test-name">{{.Name}}</td>
                                <td class="score-cell" data-sort-value="{{.Score}}">
                                    <div class="progress-bg">
                                        <div class="progress-fill" style="width: {{min (multiply .Score 100) 100.0}}%"></div>
                                    </div>
                                    <span>{{printf "%.4f" .Score}}</span>
                                </td>
                                <td class="{{if gt .Failures 2}}fail-red{{else if gt .Failures 0}}fail-amber{{end}}">{{.Failures}}</td>
                                <td>{{.Runs}}</td>
                                <td>{{if gt .Runs 0}}{{printf "%.3f" (divide .TotalTime (float64 .Runs))}}{{else}}0.000{{end}}</td>
                            </tr>
                            {{end}}
                        </tbody>
                    </table>
                </div>
            </div>
            {{end}}
        </div>
    </main>

    <script>
        const searchInput = document.getElementById('search');
        const flakyOnlyCheckbox = document.getElementById('flakyOnly');
        const suiteCards = document.querySelectorAll('.suite-card');

        function filter() {
            const query = searchInput.value.toLowerCase();
            const flakyOnly = flakyOnlyCheckbox.checked;

            suiteCards.forEach(card => {
                const suiteName = card.dataset.name.toLowerCase();
                const score = parseFloat(card.dataset.score);
                const testRows = card.querySelectorAll('.test-row');
                
                let matchesQuery = suiteName.includes(query);
                let suiteHasMatchingTest = false;

                testRows.forEach(row => {
                    const testName = row.dataset.name.toLowerCase();
                    const testMatches = testName.includes(query);
                    if (testMatches) suiteHasMatchingTest = true;
                    
                    row.classList.toggle('hidden', query !== "" && !testMatches);
                });

                const visibleDueToFlaky = !flakyOnly || score > 0;
                const visibleDueToSearch = query === "" || matchesQuery || suiteHasMatchingTest;

                card.classList.toggle('hidden', !visibleDueToFlaky || !visibleDueToSearch);
            });
        }

        searchInput.addEventListener('input', filter);
        flakyOnlyCheckbox.addEventListener('change', filter);

        // Sortable tables
        document.querySelectorAll('th').forEach(th => {
            th.addEventListener('click', () => {
                const table = th.closest('table');
                const tbody = table.querySelector('tbody');
                const rows = Array.from(tbody.querySelectorAll('tr'));
                const index = Array.from(th.parentElement.children).indexOf(th);
                const type = th.dataset.sort;
                const ascending = th.dataset.order !== 'asc';

                rows.sort((a, b) => {
                    let aVal = a.children[index].innerText;
                    let bVal = b.children[index].innerText;

                    if (a.children[index].dataset.sortValue) {
                        aVal = a.children[index].dataset.sortValue;
                        bVal = b.children[index].dataset.sortValue;
                    }

                    if (type === 'int' || type === 'float') {
                        return (parseFloat(aVal) - parseFloat(bVal)) * (ascending ? 1 : -1);
                    }
                    return aVal.localeCompare(bVal) * (ascending ? 1 : -1);
                });

                th.dataset.order = ascending ? 'asc' : 'desc';
                rows.forEach(row => tbody.appendChild(row));
            });
        });

        // Initialize state
        filter();
    </script>
</body>
</html>
`

