# Quarterly reports

This space builds the sales deck and charts every Monday, and keeps them for 30 days.

| File | What it makes |
|---|---|
| `sales_deck.ipynb` | `sales.pptx` (a chart per region) and `sales.xlsx` |
| `charts.ipynb` | `chart.html` (interactive), `chart.png` and the chart's spec |

## How a report is made

```mermaid
flowchart LR
  csv[data/sales.csv] --> deck[sales_deck.ipynb]
  csv --> charts[charts.ipynb]
  deck --> pptx[sales.pptx]
  deck --> xlsx[sales.xlsx]
  charts --> html[chart.html]
  charts --> png[chart.png]
```

- [x] Weekly schedule (`weekly-deck`, Mondays 07:00 Asia/Jakarta)
- [ ] Send the deck to the regional leads
