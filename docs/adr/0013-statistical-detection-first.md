# ADR 0013: Statistical detection before machine learning, and no language models in incident detection

Status: accepted

## Context

NetPulse turns measurements into statements about the Internet: "resolution time at this
resolver is three times the normal value from 14 of 31 nodes in 6 networks". Such a statement is
published, people act on it, and the named operator may object. It has to be right, and when
it is questioned somebody has to be able to show why the platform said it.

The honesty rules of the architecture apply (`../architecture/overview.md`): missing data is
never a success, an incident needs independent perspectives, a platform problem suppresses
Internet conclusions, and observations, hypotheses and confirmed causes are kept apart.

The data at the start is thin: tens of nodes, weeks of history, almost no labelled incidents.

## Decision

Detection and correlation use explicit statistics and rules.

- Baselines per series come from the rollups, with robust statistics (medians and deviation
  measures that tolerate outliers), seasonal profiles and smoothing.
- An anomaly is a deviation from the baseline that passes a significance test for the number
  of observations and persists over more than one evaluation.
- The correlator groups anomalies into incidents by rules on target, provider, network and
  region, and requires independent perspectives: distinct networks, not just distinct nodes.
- Confidence is a documented weighted sum of named components
  (`../architecture/incidents.md`). Every incident stores the evidence it was built from.
- Texts on incident pages are generated from templates filled with measured facts.

Not used in the detection path: trained models, and language models in any role. No language
model decides whether an incident exists, how severe it is, what caused it, or how it is
worded.

## Alternatives considered

**Learned anomaly detection** (for example forecasting models or unsupervised outlier
detection on the measurement series). Can find patterns that fixed rules miss. Rejected as the
first method:

- There is no training data. Models fitted to a few weeks from twenty nodes would learn the
  quirks of those nodes.
- A threshold can be explained to the operator of a measured service. A model score cannot, at
  least not in a sentence.
- The network changes constantly as nodes join and leave. A model's idea of normal would be
  out of date most of the time.

**A language model that reads measurements and writes the incident.** Rejected:

- It can state things that were not measured, fluently. The product's value is that every
  sentence is backed by a count of nodes and networks.
- Its output is not reproducible. The same evidence must always give the same incident.
- It would send operational data to a model provider or require running a model next to the
  server, for a task templates do adequately.

**A language model for wording only**, with facts supplied. Less risky. Still rejected for the
public record: the wording of a hypothesis is exactly where an unmeasured claim slips in, and
the texts are short and regular enough for templates in two languages.

**Rules without statistics** (fixed thresholds such as "loss above 5 percent"). Simplest.
Rejected: a threshold that fits a resolver in Frankfurt is wrong for a path to a remote island.
Baselines per series are needed.

## Consequences

Good:

- Every incident can be traced to series, baselines, thresholds and the nodes behind them.
- The same input gives the same output, so detection can be tested with recorded scenarios.
- No model files, no training pipeline, no external inference service.
- Thresholds are settings an operator can read and change.

Costs and risks:

- Rules find what somebody thought of. Slow degradations, unusual combinations and new failure
  shapes can be missed.
- Many thresholds and weights are judgement calls made before real data existed. They need
  tuning against recorded incidents, and each change shifts what becomes public.
- Seasonal baselines need history. A new target or a new region has weak baselines for its
  first weeks and must be reported as insufficient data rather than as normal.
- Template texts are stiff, and every new kind of statement needs a new template in each
  language.
- Correlation rules encode assumptions about how failures spread (by provider, by network, by
  region). A failure along an unmodelled dimension produces several unrelated incidents.
- With few nodes the significance tests rarely pass. The platform will stay silent about real
  problems it cannot prove. That is intended, and it will look like blindness.

## When to revisit

Learned methods become reasonable when three things exist: a year of data from a stable set of
nodes, a labelled set of past incidents including false positives, and an evaluation that
compares a candidate with the rules on that set. Even then a model would propose anomalies, and
the rules about independent perspectives and stored evidence would still decide what becomes an
incident.

The exclusion of language models covers detection, severity, cause and public wording. It does
not cover tools outside that path, such as search over documentation.
