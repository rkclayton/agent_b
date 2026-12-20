# Tool execution approval audit

The operator chooses the approval mode and identity independently. Registry dispatch checks tool availability and the tool's own boundaries. The runner owns requests for approval. The following table names the execution paths and the tests that exercise their decisions.

| Execution path | Approval or grant | Test |
| --- | --- | --- |
| Normal chat, including Run as you mode | Off/boundary-only skips ordinary policy. Mutating asks for file mutations and command starts; All asks for every ordinary tool. Tool-specific policy and folder checks still apply. | `TestGateRequiredMatrix`, `TestShellApprovalMatrixByServiceAccountPosture` |
| Service call | Method and operation policy for the target service; a chat grant covers only the service and method. | `TestCallServiceApprovalPolicy2rh`, `TestServiceCallChatGrantCoversItsServiceAndMethod34w` |
| Process management | Start has the shell approval policy. Managing an existing run-owned process asks under All. | `TestProcessStartAsksExactlyWhenShellAsks` |
| Helper's ordinary read | Normal policy plus the parent's tool availability and the helper's own tool list. | `TestHelperToolsComeFromWhatWouldDispatch2rt12`, `TestUnavailableIdentityStillAsksForRead3al` |
| Helper's isolated writes | Disposable copy; ordinary parent write approval before applying a conflict-free return. | `TestHelperReturnRequiresParentApproval3al`, `TestWritingHelpersApplyWholeOrKeepCollision2rt` |
| Helper's named service | Task-scoped GET/HEAD grant for the single destination; underlying credentials and service policy apply. | `TestHelperReadsOneServiceThroughItsGrant347`, `TestReadGrantRestrictsTheHelper347` |
| Helper's other model | Parent connection approval, optionally held for that chat. | `TestDelegateConnectionApprovalOnceAndUnattendedRefusal2rt`, `TestHelperConnectionRemembersOnlyAChatAnswer34w` |
| Attended scheduled job | Ordinary approval rules; the job can pause for a response. | `TestScheduledRunAsksUnlessUnattendedWasChosen2vf` |
| Unattended scheduled job or helper | A decision requiring a card is refused and recorded; an ordinary operation permitted by policy can run. | `TestUnattendedRefusesEveryCardKindAndRecordsIt` |
| Service identity unavailable, main-chat read | Read fallback uses the usual policy and then operator identity. Mutations are refused except permitted scratch operations. | `TestUnprovisionedServiceIdentityAllowsScratchAndOperatorWindow2kc`, `TestUnavailableIdentityStillAsksForRead3al` |
| Operator identity retry | Explicit boundary decision for the failed call; denial never retries. | `TestOperatorOverrideRequiresApprovalEvenWhenApprovalModeOff`, `TestOperatorOverrideDenialDoesNotRetry` |
| Configured operator command | Command-specific boundary approval; a remembered grant matches its executable. | `TestConfiguredOperatorCommandNeverUsesServiceIdentity`, `TestConfiguredOperatorCommandDenialNamesRuleAndDoesNotFallBack` |
| Command after untrusted input | Independent confirmation before operator invocation, once or for the chat. | `TestOperatorConfirmationProtectsShellAndScriptAfterUntrustedInput`, `TestOperatorConfirmationChatChoice` |
| Outside-folder access | Boundary approval for the actual target; once or trust the named folder. | `TestTheFolderCardAlwaysOnceNo2q4`, `TestACardAnsweredFolderRunsItsAction2q3` |
| Connector proposal | Validated proposal and policy card even in Off; exact connector standing approval where the card offers it. | `TestConnectorChangeAlwaysUsesApprovalAndHotReloadsForRead`, `TestInvalidConnectorProposalReturnsWithoutApproval2ze` |
| Skills-root mutation | A fresh policy decision for every mutation, including shell edits, regardless of mode or stored file grant. | `TestSkillWriteAlwaysRaisesCardAndHonorsDecision2vh`, `TestSkillMutationIgnoresSavedFileApproval3al`, `TestSkillShellWriteRaisesSameCardWhenApprovalModeIsOff2vh` |
| Agent-owned skill or instruction proposal | Owned skill storage uses the agent's ownership checks; replacement instructions require explicit approval. | `TestAgentOwnedSkillsAndInstructionApproval3aj` |
| One-time decision | Only the call on the pending card; subsequent call asks again. | `TestRunScriptOnceStillPromptsNextCallAndDenyStillRefuses` |
| Shell run/chat grant | Shell policy or boundary grant for the specified run or chat, cleared at its lifecycle boundary. | `TestShellBoundaryGrantRerunsAndCoversLaterShellCalls`, `TestShellSessionGrantCrossesRunsAndLapsesOnClose` |
| File identity grant | File tools only, within granted chat scope and ordinary filesystem checks. | `TestFileToolSessionGrantPersistsAcrossRunsAndLapsesOnClose`, `TestFileGrantToolContractNeverIncludesShell` |
| Identity chat grant | Operator identity for the kind on the card (file or command), independent of other kinds. | `TestRunAsYouChatGrantCoversOnlyItsKindOfTool` |
| Policy chat grant | Named tool/action; expires with the chat. | `TestPolicyChatGrantLapsesWithSession` |
| Standing grant | Profile, exact tool, card kind, and named subject, including exact command invocation or credential revision/destination; outside-content cards do not offer Always. Older grants retain their original reach. Revocation removes it. | `TestAlwaysAllowIsKeptPerToolAndCard34w`, `TestAGrantSavedBeforeItNamedItsToolKeepsItsReach34w`, `TestRevokeTurnsTheCommandConfirmationBackOn34w` |
| Credential | Ask-before-use setting; once, credential-specific session grant with idle expiry, or explicit Always for the credential revision and destination before retrieval. | `TestRunnerCredentialGateBeforeVaultRead2ye`, `TestCredentialApprovalScopes2ye` |
| Operator Settings mutation | Verified operator HTTP client authorizes identity and command policy changes; these are direct operator actions. | `TestOperatorContextEnableRequiresOperatorOwnedHTTPClient`, `TestOperatorCommandPolicyConfigRequiresVerifiedOperator` |
| Photo question | Linked phone response only; timeout reacquires the model slot. | `TestPhotoQuestionTimeoutReacquiresModelSlot` |
| Question or cycle | Question answer is not an execution grant; cycle continuation applies only to that cycle. Unattended refuses cards. | `TestAskPausesForTypedOrChoiceAnswerAndNeverPausesUnattended2rj`, `TestCycleDecisionPausesAndAcceptsOnlyContinueOrStop` |

## Registry call sites

`Registry.Call` and `Registry.CallAsOperator` are wrappers around their detailed variants and have no production callers. Model calls enter `executeTool` through `run_phases.go`. `callDetailed` dispatches ordinary approved calls, `callFileAsOperator` dispatches permitted skill/capture reads, approved or granted file retries and the policy-checked identity-unavailable read fallback, `operatorOverride` dispatches an explicitly authorized retry, and `callShellAsOperator` dispatches a command under its identity grant. Configured executable rules pass through `executeOperatorCommand`. Registry calls to individual tools and subordinate reads or batch operations use the initiating call's scoped checks. Helper returns and connection selection use the parent's gate in `delegate_write.go`. The protected Settings routes use authenticated operator actions rather than registry execution.

`WaitDecision` applies the selected mode. `WaitPolicyDecision` and `WaitBoundaryDecision` refuse unattended before looking up standing grants, then either use a matching grant or wait for the pending card's allowed answer. Credential, question, photo and cycle waits have their own decision scopes. A canceled, superseded or invalid card cannot execute the call. The approval endpoint requires the launch mutation token.
