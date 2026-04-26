# flake-report

Identifies flaky tests from JUnit XML files using exponential decay scoring.
Recent failures weigh more. Outputs an interactive HTML report.

## Install
  go install github.com/YOURUSERNAME/flake-report@latest

## Usage
  # Download artifacts from GitHub Actions first:
  gh run download RUN_ID --repo mindersec/minder --dir ./junit-xmls

  # Generate report:
  flake-report -dir ./junit-xmls -out report.html
  open report.html

## Scoring
  score = Σ (failures × 0.6^run_index)
  run_index=0 is the most recent file. Higher score = flakier = top of report.

## Flags
  -dir         Directory of JUnit XML files (default ".")
  -out         Output HTML file (default: stdout)
  -min-score   Only show suites with score >= value