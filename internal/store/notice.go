package store

// CorrectionJobKind is the retired job that emailed a one-line correction
// notice after a withdrawal (PRD 10.5 step 5). nomisod no longer queues or
// runs it (docs/PRD-oss.md section 4); it retires any left at start-up.
const CorrectionJobKind = "correction"
