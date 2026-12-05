package model

// HadirLocalResult describes what happened to the local finger_unit rows.
type HadirLocalResult struct {
	Updated   bool   `json:"updated"`
	Kehadiran string `json:"kehadiran"`
}

// HadirPCareResult describes the PCare pendaftaran synchronization. It is
// deliberately separate from the local result: a PCare failure never undoes a
// successful local attendance update.
type HadirPCareResult struct {
	Status   string `json:"status"`
	Attempts int    `json:"attempts"`
	Message  string `json:"message,omitempty"`
}

// HadirResult is the response of POST /api/v1/apm/hadir.
type HadirResult struct {
	Status   string           `json:"status"`
	Local    HadirLocalResult `json:"local"`
	PCare    HadirPCareResult `json:"pcare"`
	Warnings []string         `json:"warnings"`
	VisitID  int64            `json:"visit_id,omitempty"`
}
