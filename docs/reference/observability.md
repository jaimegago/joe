# Observability with OpenTelemetry

Joe uses OpenTelemetry for observability - traces and metrics.

## Why OpenTelemetry?

✅ **Industry standard** - CNCF graduated project
✅ **Vendor neutral** - Export to any backend (Prometheus, Jaeger, DataDog, etc.)
✅ **Complete observability** - Traces, metrics, and logs in one framework
✅ **Distributed tracing** - Track requests across services
✅ **Cost tracking** - Token usage metrics for LLM cost estimation

## Architecture

```
┌─────────────┐
│     joe     │
└──────┬──────┘
       │
       v
┌─────────────────────────────────────────┐
│         Observability Layer             │
│  ┌────────────────────────────────────┐ │
│  │  InstrumentedAdapter (Decorator)   │ │
│  │  - Traces (spans)                  │ │
│  │  - Metrics (counters, histograms)  │ │
│  │  - Context propagation             │ │
│  └─────────────┬──────────────────────┘ │
└────────────────┼────────────────────────┘
                 │
       ┌─────────┴─────────┐
       v                   v
┌──────────────┐    ┌──────────────┐
│ Claude API   │    │ Gemini API   │
└──────────────┘    └──────────────┘
       │                   │
       v                   v
┌──────────────────────────────────┐
│       Telemetry Backends         │
│  - Prometheus (metrics)          │
│  - Jaeger (traces)               │
│  - Stdout (development)          │
│  - OTLP (any backend)            │
└──────────────────────────────────┘
```

The `InstrumentedAdapter` (`internal/llm/instrumented.go`) is the active
instrumentation path and is wired into the running binary: it is the outermost
wrapper of the live LLM chain, constructed by `internal/core/llmchain.go`
`BuildLLMChain` — the single chain-construction site shared by boot
(`cmd/joe/server.go`) and both model-swap handlers — so every live adapter, boot
or hot-swapped, emits identical LLM metrics and spans. The `llm.*` metric names
are inline literals in `instrumented.go` (not in `metric_names.go`).

## Configuration

### Environment Variables

```bash
# Enable/disable OpenTelemetry
export OTEL_ENABLED=true

# Tracing
export OTEL_TRACES_ENABLED=true
export OTEL_TRACES_EXPORTER=stdout  # stdout, otlp, none
export OTEL_EXPORTER_OTLP_ENDPOINT=localhost:4317

# Metrics
export OTEL_METRICS_ENABLED=true
export OTEL_METRICS_EXPORTER=prometheus  # prometheus, none
export OTEL_METRICS_PORT=9090
```

### Exporters

**Stdout (Development)**
```bash
export OTEL_TRACES_EXPORTER=stdout
export OTEL_METRICS_EXPORTER=none
make run
```

**Prometheus (Production)**
```bash
export OTEL_METRICS_EXPORTER=prometheus
export OTEL_METRICS_PORT=9090
make run

# Metrics available at http://localhost:9090/metrics
```

**OTLP (Jaeger, DataDog, etc.)**
```bash
export OTEL_TRACES_EXPORTER=otlp
export OTEL_EXPORTER_OTLP_ENDPOINT=localhost:4317
make run
```

## Metrics

### LLM Call Metrics

| Metric Name | Type | Description | Labels |
|-------------|------|-------------|--------|
| `llm.requests` | Counter | Number of API requests | provider, model, operation |
| `llm.errors` | Counter | Number of failed requests | provider, model, operation, api_error_code |
| `llm.tokens.input` | Counter | Input tokens consumed | provider, model, operation |
| `llm.tokens.output` | Counter | Output tokens consumed, thinking included | provider, model, operation |
| `llm.request.duration` | Histogram | Request latency in ms | provider, model, operation, error |

### What the token counts mean

Joe keeps every token meter on one basis: **input plus output**.

- **Input** is every token billed at the input price. For Gemini that is the prompt
  count plus the tool-use prompt count.
- **Output** is every token billed at the output price: the answer and the model's
  thinking (reasoning) tokens together. Gemini reports the two apart and Joe adds them.
  Anthropic's `output_tokens` and an OpenAI-compatible `completion_tokens` already
  include thinking, and Joe passes them through.
- **Thinking** is how many of the output tokens were thinking. It is a figure inside
  output, never added to it. It is absent when the provider gives no breakdown.
- **Joe's total** is input plus output. The two counters above, the token counts on the
  task response, the recorded cost, the cost limits and the session token ceiling all
  derive from those two counts.

The provider's own stated total is evidence, not a meter. It is on the trace span as
`llm.tokens.total`, and nothing budgets, prices or reports from it. When it disagrees
with input plus output, Joe logs a warning, `llm_provider_total_disagreement`, carrying
both totals and the difference (`uncounted_tokens`), and changes no count. A stated
total above input plus output means the provider counted tokens in a category Joe does
not count.

### Example Prometheus Queries

**Request rate:**
```promql
rate(llm_requests_total[5m])
```

**Error rate:**
```promql
rate(llm_errors_total[5m]) / rate(llm_requests_total[5m])
```

**P95 latency:**
```promql
histogram_quantile(0.95, rate(llm_request_duration_bucket[5m]))
```

**Token usage per minute:**
```promql
rate(llm_tokens_input_total[1m]) * 60
```

**Cost estimation (Gemini):**
```promql
(
  rate(llm_tokens_input_total{llm_provider="gemini"}[1h]) * 60 * 60 * 0.075 / 1000000
) + (
  rate(llm_tokens_output_total{llm_provider="gemini"}[1h]) * 60 * 60 * 0.30 / 1000000
)
```

## Traces

### Span Structure

Each LLM call creates a span with attributes:

```
llm.chat
├── llm.provider: "gemini"
├── llm.model: "gemini-2.0-flash"
├── llm.messages.count: 3
├── llm.tools.count: 2
├── llm.tokens.input: 156
├── llm.tokens.output: 89
├── llm.tokens.total: 245
├── llm.tool_calls.count: 1
└── llm.duration_ms: 523
```

`llm.tokens.total` is the total the provider stated for the call. A provider that states
none (Anthropic) shows input plus output there. See
[What the token counts mean](#what-the-token-counts-mean).

### Distributed Tracing

OpenTelemetry automatically propagates context across services:

```
User Request
  └── Agent.Run
      └── LLM.Chat (span)
          ├── tool_execution_1 (potential future span)
          └── tool_execution_2 (potential future span)
```

## Integration Examples

### Local Development (Stdout)

```bash
export OTEL_TRACES_EXPORTER=stdout
make run
```

Output:
```json
{
  "Name": "llm.chat",
  "SpanContext": {
    "TraceID": "4bf92f3577b34da6a3ce929d0e0e4736",
    "SpanID": "00f067aa0ba902b7"
  },
  "Attributes": [
    {"Key": "llm.provider", "Value": {"Type":"STRING","Value":"gemini"}},
    {"Key": "llm.model", "Value": {"Type":"STRING","Value":"gemini-2.0-flash"}},
    {"Key": "llm.tokens.input", "Value": {"Type":"INT64","Value":156}},
    {"Key": "llm.tokens.output", "Value": {"Type":"INT64","Value":89}}
  ]
}
```

### Prometheus + Grafana

**1. Start Prometheus:**
```bash
# prometheus.yml
global:
  scrape_interval: 15s

scrape_configs:
  - job_name: 'joe'
    static_configs:
      - targets: ['localhost:9090']

# Run
prometheus --config.file=prometheus.yml
```

**2. Start Joe:**
```bash
export OTEL_METRICS_EXPORTER=prometheus
export OTEL_METRICS_PORT=9090
make run
```

**3. Query metrics:**
```bash
curl http://localhost:9090/metrics
```

### Jaeger (Distributed Tracing)

**1. Start Jaeger:**
```bash
docker run -d --name jaeger \
  -p 4317:4317 \
  -p 16686:16686 \
  jaegertracing/all-in-one:latest
```

**2. Configure Joe:**
```bash
export OTEL_TRACES_EXPORTER=otlp
export OTEL_EXPORTER_OTLP_ENDPOINT=localhost:4317
make run
```

**3. View traces:**
Open http://localhost:16686

### DataDog

```bash
export OTEL_TRACES_EXPORTER=otlp
export OTEL_EXPORTER_OTLP_ENDPOINT=<datadog-agent>:4317
export DD_ENV=production
export DD_SERVICE=joe
export DD_VERSION=0.1.0
make run
```

## Package Organization

```
internal/
├── observability/              # Observability package (OpenTelemetry setup)
│   ├── otel.go                # Provider setup (traces + metrics), config from env
│   ├── metrics.go             # Named metric definitions
│   ├── metric_names.go        # Metric name constants (tools.*, adapters.*, graph.*, http.*, coreagent.*, joe.build.info — not llm.*)
│   └── http_metrics.go        # HTTP middleware metrics
│
├── llm/                       # LLM clients (business logic only)
│   ├── claude/
│   ├── gemini/
│   └── instrumented.go        # InstrumentedAdapter: wraps LLMAdapter with OTel metrics/traces; the llm.* metric names are inline literals here
```

**Design Principles:**
- ✅ Instrumentation separate from business logic
- ✅ Decorator pattern for composability
- ✅ Standard OpenTelemetry conventions
- ✅ Vendor-neutral exporters
- Vendor-neutral

## Cost Tracking

### Recorded usage

Joe writes one `llm_usage` row per LLM call, with the call's `input_tokens`,
`output_tokens`, `thinking_tokens` and estimated cost. The cost is input tokens and
output tokens times the model's two prices. The output price covers every output token,
thinking included, so thinking is never priced on its own.

`thinking_tokens` is a count inside `output_tokens`. It is NULL when the provider gave no
thinking breakdown for the call. **NULL means not recorded; for a thinking model, the
row's `output_tokens` may leave thinking out.** NULL never means zero: a row with a
recorded `0` is a call that did not think.

### Estimating from metrics

Use token metrics to estimate API costs:

**Gemini Pricing:**
- Input: $0.075 per 1M tokens
- Output: $0.30 per 1M tokens

**Prometheus query for hourly cost:**
```promql
(
  increase(llm_tokens_total{provider="gemini",token_type="input"}[1h]) * 0.075 / 1000000
) + (
  increase(llm_tokens_total{provider="gemini",token_type="output"}[1h]) * 0.30 / 1000000
)
```

**Create alerts:**
```yaml
groups:
  - name: joe_cost
    rules:
      - alert: HighLLMCost
        expr: |
          (
            rate(llm_tokens_total{token_type="input"}[1h]) * 3600 * 0.075 / 1000000
          ) + (
            rate(llm_tokens_total{token_type="output"}[1h]) * 3600 * 0.30 / 1000000
          ) > 10
        annotations:
          summary: "LLM costs exceeding $10/hour"
```

## Best Practices

1. **Always propagate context** - Pass `ctx` through function calls
2. **Add custom attributes** - Enrich spans with relevant data
3. **Use semantic conventions** - Follow OpenTelemetry naming
4. **Sample in production** - Use `AlwaysSample()` for development, configure sampling for production
5. **Monitor costs** - Set up alerts on token usage
6. **Export to multiple backends** - Use different backends for different purposes

## Testing

Run with instrumentation enabled:
```bash
make test