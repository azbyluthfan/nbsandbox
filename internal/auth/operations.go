// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package auth

// Op names an API operation, whatever the transport: an HTTP route and the
// gRPC method that do the same thing name the same Op, so they need the same
// scope. A test checks both transports cover the same operations.
type Op string

// The operations. gRPC methods have these names.
const (
	OpCreateSpace Op = "CreateSpace"
	OpListSpaces  Op = "ListSpaces"
	OpGetSpace    Op = "GetSpace"
	OpUpdateSpace Op = "UpdateSpace"
	OpDeleteSpace Op = "DeleteSpace"

	OpListMembers   Op = "ListMembers"
	OpPutMember     Op = "PutMember"
	OpDeleteMember  Op = "DeleteMember"
	OpTransferSpace Op = "TransferSpace"

	OpUploadFiles  Op = "UploadFiles"
	OpListFiles    Op = "ListFiles"
	OpGetFile      Op = "GetFile"
	OpPutFile      Op = "PutFile"
	OpMoveFile     Op = "MoveFile"
	OpDeleteFile   Op = "DeleteFile"
	OpCreateFolder Op = "CreateFolder"

	OpCreateConnection       Op = "CreateConnection"
	OpListConnections        Op = "ListConnections"
	OpListDefinedConnections Op = "ListDefinedConnections"
	OpGetConnection          Op = "GetConnection"
	OpUpdateConnection       Op = "UpdateConnection"
	OpDeleteConnection       Op = "DeleteConnection"
	OpGetSpaceConnections    Op = "GetSpaceConnections"
	OpSetSpaceConnections    Op = "SetSpaceConnections"
	OpGetSpaceNames          Op = "GetSpaceNames"
	OpSetSpaceNames          Op = "SetSpaceNames"

	OpGetSpacePackages   Op = "GetSpacePackages"
	OpBuildSpacePackages Op = "BuildSpacePackages"

	OpListFunctions       Op = "ListFunctions"
	OpGetFunction         Op = "GetFunction"
	OpDeleteFunction      Op = "DeleteFunction"
	OpPublishFunction     Op = "PublishFunction"
	OpGetFunctionVersion  Op = "GetFunctionVersion"
	OpGetFunctionContract Op = "GetFunctionContract"
	OpInvokeFunction      Op = "InvokeFunction"

	// Schedules: runs started at set times, as their creator.
	OpListSchedules     Op = "ListSchedules"
	OpCreateSchedule    Op = "CreateSchedule"
	OpGetSchedule       Op = "GetSchedule"
	OpUpdateSchedule    Op = "UpdateSchedule"
	OpDeleteSchedule    Op = "DeleteSchedule"
	OpPauseSchedule     Op = "PauseSchedule"
	OpResumeSchedule    Op = "ResumeSchedule"
	OpFireSchedule      Op = "FireSchedule"
	OpListScheduleFires Op = "ListScheduleFires"

	OpGetRuntime     Op = "GetRuntime"
	OpListImages     Op = "ListImages"
	OpGetCompletions Op = "GetCompletions"
	OpListWorkers    Op = "ListWorkers"

	OpCreateRun       Op = "CreateRun"
	OpListRuns        Op = "ListRuns"
	OpGetRun          Op = "GetRun"
	OpCancelRun       Op = "CancelRun"
	OpGetRunResult    Op = "GetRunResult"
	OpDeleteRun       Op = "DeleteRun"
	OpGetRunNotebook  Op = "GetRunNotebook"
	OpGetRunHTML      Op = "GetRunHTML"
	OpListArtifacts   Op = "ListArtifacts"
	OpGetArtifact     Op = "GetArtifact"
	OpPromoteArtifact Op = "PromoteArtifact"
	OpGetRunLog       Op = "GetRunLog"
	OpGetRunUsage     Op = "GetRunUsage"
	OpFollowRunLog    Op = "FollowRunLog"

	OpFollowRunEvents   Op = "FollowRunEvents"
	OpFollowSpaceEvents Op = "FollowSpaceEvents"

	OpAdminListSpaces  Op = "AdminListSpaces"
	OpAdminUpdateSpace Op = "AdminUpdateSpace"
	OpAdminDeleteSpace Op = "AdminDeleteSpace"
	OpAdminListRuns    Op = "AdminListRuns"
	OpAdminCancelRun   Op = "AdminCancelRun"
	OpAdminGetDrain    Op = "AdminGetDrain"
	OpAdminSetDrain    Op = "AdminSetDrain"
	OpAdminListAudit   Op = "AdminListAudit"
	// OpAdminPauseSchedule pauses any schedule (an offboarded creator).
	OpAdminPauseSchedule Op = "AdminPauseSchedule"

	// Interactive sessions: a notebook's live kernel.
	OpOpenSession              Op = "OpenSession"
	OpListSessions             Op = "ListSessions"
	OpGetSession               Op = "GetSession"
	OpGetSessionUsage          Op = "GetSessionUsage"
	OpEndSession               Op = "EndSession"
	OpInterruptSession         Op = "InterruptSession"
	OpRestartSession           Op = "RestartSession"
	OpSyncSession              Op = "SyncSession"
	OpSessionChannel           Op = "SessionChannel"
	OpReplaceSessionCredential Op = "ReplaceSessionCredential"

	OpAdminListSessions Op = "AdminListSessions"
	OpAdminEndSession   Op = "AdminEndSession"

	// gRPC only: REST serves these on the same route as their twin, as a
	// stream when asked (Accept: text/event-stream).
	OpFollowRunResult      Op = "FollowRunResult"
	OpInvokeFunctionStream Op = "InvokeFunctionStream"
)

// twins maps a gRPC-only streaming operation to the REST operation that
// serves it too.
var twins = map[Op]Op{
	OpFollowRunResult:      OpGetRunResult,
	OpInvokeFunctionStream: OpInvokeFunction,
}

// RESTTwin is the operation whose REST route also serves op ("" when op
// has a route of its own).
func (op Op) RESTTwin() Op { return twins[op] }

// opScopes is the scope each operation needs.
var opScopes = map[Op]string{
	OpCreateSpace: ScopeSpacesWrite,
	OpListSpaces:  ScopeRead,
	OpGetSpace:    ScopeRead,
	OpUpdateSpace: ScopeSpacesWrite,
	OpDeleteSpace: ScopeSpacesWrite,

	OpListMembers:   ScopeRead,
	OpPutMember:     ScopeSpacesWrite,
	OpDeleteMember:  ScopeSpacesWrite,
	OpTransferSpace: ScopeSpacesWrite,

	OpUploadFiles:  ScopeFilesWrite,
	OpListFiles:    ScopeRead,
	OpGetFile:      ScopeRead,
	OpPutFile:      ScopeFilesWrite,
	OpMoveFile:     ScopeFilesWrite,
	OpDeleteFile:   ScopeFilesWrite,
	OpCreateFolder: ScopeFilesWrite,

	OpGetSpacePackages:   ScopeRead,
	OpBuildSpacePackages: ScopeRuns,

	OpListFunctions:       ScopeRead,
	OpGetFunction:         ScopeRead,
	OpDeleteFunction:      ScopeFunctionsPublish,
	OpPublishFunction:     ScopeFunctionsPublish,
	OpGetFunctionVersion:  ScopeRead,
	OpGetFunctionContract: ScopeRead,
	OpInvokeFunction:      ScopeFunctionsInvoke,

	// Schedules keep acting after the token that made them has expired:
	// changing them needs their own scope (docs/project/plan-scheduled-runs.md, S2).
	OpListSchedules:     ScopeRead,
	OpCreateSchedule:    ScopeSchedules,
	OpGetSchedule:       ScopeRead,
	OpUpdateSchedule:    ScopeSchedules,
	OpDeleteSchedule:    ScopeSchedules,
	OpPauseSchedule:     ScopeSchedules,
	OpResumeSchedule:    ScopeSchedules,
	OpFireSchedule:      ScopeSchedules,
	OpListScheduleFires: ScopeRead,

	OpGetRuntime:     ScopeRead,
	OpListImages:     ScopeRead,
	OpGetCompletions: ScopeRead,
	OpListWorkers:    ScopeRead,

	OpCreateRun:       ScopeRuns,
	OpListRuns:        ScopeRead,
	OpGetRun:          ScopeRead,
	OpCancelRun:       ScopeRuns,
	OpGetRunResult:    ScopeRead,
	OpDeleteRun:       ScopeRuns,
	OpGetRunNotebook:  ScopeRead,
	OpGetRunHTML:      ScopeRead,
	OpListArtifacts:   ScopeRead,
	OpGetArtifact:     ScopeRead,
	OpPromoteArtifact: ScopeFilesWrite,
	OpGetRunLog:       ScopeRead,
	OpGetRunUsage:     ScopeRead,
	OpFollowRunLog:    ScopeRead,

	OpFollowRunEvents:   ScopeRead,
	OpFollowSpaceEvents: ScopeRead,

	OpAdminListSpaces:  ScopeAdmin,
	OpAdminUpdateSpace: ScopeAdmin,
	OpAdminDeleteSpace: ScopeAdmin,
	OpAdminListRuns:    ScopeAdmin,
	OpAdminCancelRun:   ScopeAdmin,
	OpAdminGetDrain:    ScopeAdmin,
	OpAdminSetDrain:    ScopeAdmin,
	OpAdminListAudit:   ScopeAdmin,

	OpAdminPauseSchedule: ScopeAdmin,

	// Sessions have their own scope (v0.6): a token that opens sessions
	// needn't be able to start runs, nor the other way round.
	OpOpenSession:              ScopeSessions,
	OpListSessions:             ScopeRead,
	OpGetSession:               ScopeRead,
	OpGetSessionUsage:          ScopeRead,
	OpEndSession:               ScopeSessions,
	OpInterruptSession:         ScopeSessions,
	OpRestartSession:           ScopeSessions,
	OpSyncSession:              ScopeSessions,
	OpSessionChannel:           ScopeSessions,
	OpReplaceSessionCredential: ScopeSessions,

	OpAdminListSessions: ScopeAdmin,
	OpAdminEndSession:   ScopeAdmin,

	// Connections hold credentials: changing them, or which ones a space
	// uses, needs their own scope; reading them (never their secrets)
	// needs read.
	OpCreateConnection:       ScopeConnections,
	OpListConnections:        ScopeRead,
	OpListDefinedConnections: ScopeRead,
	OpGetConnection:          ScopeRead,
	OpUpdateConnection:       ScopeConnections,
	OpDeleteConnection:       ScopeConnections,
	OpGetSpaceConnections:    ScopeRead,
	OpSetSpaceConnections:    ScopeConnections,
	OpGetSpaceNames:          ScopeRead,
	OpSetSpaceNames:          ScopeConnections,

	OpFollowRunResult:      ScopeRead,
	OpInvokeFunctionStream: ScopeFunctionsInvoke,
}

// Scope returns the scope op needs ("" for an unknown operation, which
// callers must refuse).
func (op Op) Scope() string { return opScopes[op] }

// AllOps lists every operation, for tests.
func AllOps() []Op {
	out := make([]Op, 0, len(opScopes))
	for op := range opScopes {
		out = append(out, op)
	}
	return out
}
