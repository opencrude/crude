package conversation

// Host execution consent is specific to one planning investigation. An ordinary
// tool approval (including an automatic one) cannot grant this authority.
const PlanInvestigationHostOperation = "plan_investigation_host"
const PlanInvestigationHostAllow = "allow_investigation"

// RequiresHumanConsent identifies confirmation operations that neither
// Auto Review nor YOLO can answer. Questions use their own response lane.
func RequiresHumanConsent(operation string) bool {
	return operation == PlanInvestigationHostOperation || operation == ModelSwitchOperation
}
