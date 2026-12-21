#!/bin/sh
# Stands for the tmux of a host. It writes the out-of-memory score it started with beside itself, and does not start.
cat /proc/self/oom_score_adj >>"$(dirname "$0")/link-score" 2>/dev/null || echo none >>"$(dirname "$0")/link-score"
exit 1
