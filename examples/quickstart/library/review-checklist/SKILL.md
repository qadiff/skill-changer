---
name: review-checklist
description: Review a patch for observable regressions and identify focused checks that distinguish each finding from a false alarm.
license: Apache-2.0
---

Trace changed branches to the caller that receives the result. For each finding,
give the input that reaches the branch, the expected result, and the actual
result. Use a file location so the author can reproduce it.
