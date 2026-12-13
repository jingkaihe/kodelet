import { ApprovalPage } from '../components/auth/ApprovalPage';
import { AuthDetailList, AuthNotice, formatAuthTimestamp } from '../components/auth/AuthPageShell';
import {
  type ApprovalFlow,
  type ApprovalViewProps,
  useApproval,
} from '../components/auth/useApproval';
import apiService from '../services/api';
import type { RunnerEnrollmentAuthorization } from '../types';

// Replacement consent belongs to the reviewed request, never to a subsequent code.
interface Enrollment extends RunnerEnrollmentAuthorization {
  replaceConfirmed: boolean;
}

const runnerEnrollment: ApprovalFlow<Enrollment> = {
  title: 'Approve runner enrollment',
  requestName: 'runner enrollment',
  getPrincipal: () => apiService.getRunnerEnrollmentPrincipal(),
  async lookup(code) {
    const { enrollment } = await apiService.submitRunnerEnrollmentDecision(code, 'lookup');
    return enrollment && { ...enrollment, replaceConfirmed: false };
  },
  decide: (request, decision) =>
    apiService.submitRunnerEnrollmentDecision(
      request.userCode,
      decision,
      decision === 'approve' && request.replaceConfirmed
    ),
};

interface RunnerEnrollmentPageViewProps extends ApprovalViewProps {
  enrollment: RunnerEnrollmentAuthorization | null;
  replaceConfirmed: boolean;
  onReplaceConfirmedChange: (confirmed: boolean) => void;
}

export function RunnerEnrollmentPageView({
  enrollment,
  replaceConfirmed,
  onReplaceConfirmedChange,
  ...props
}: RunnerEnrollmentPageViewProps) {
  const runnerName = enrollment?.displayName || enrollment?.host.hostname || 'Unnamed runner';
  return (
    <ApprovalPage
      view={props}
      requestName={runnerEnrollment.requestName}
      requestStatus={enrollment?.status}
      entryTitle="Runner enrollment"
      entryDescription="Enter the code shown in the runner terminal."
      codeWarning="Only use a code from a runner you control."
      codeId="runner-enrollment-code"
      codeLabel="Enrollment code"
      reviewDescription="Confirm the runner, host, and workspace."
      approveLabel="Approve runner"
      approveDisabled={enrollment?.replaceNeeded && !replaceConfirmed}
      approvedTitle="Runner approved"
      deniedTitle="Runner denied"
    >
      {enrollment ? (
        <>
          <AuthNotice tone="warning">Only approve a runner you control.</AuthNotice>
          <AuthDetailList
            items={[
              { label: 'Code', value: enrollment.userCode, mono: true },
              { label: 'Runner', value: runnerName },
              {
                label: 'Host',
                value: `${enrollment.host.hostname || 'Unknown host'} (${enrollment.host.os}/${enrollment.host.arch})`,
              },
              { label: 'Workspace', value: enrollment.workspace.path, mono: true },
              { label: 'Public-key fingerprint', value: enrollment.fingerprint, mono: true },
              { label: 'Expires', value: formatAuthTimestamp(enrollment.expiresAt) },
            ]}
          />
          {enrollment.replaceNeeded ? (
            <label className="auth-replacement-confirmation">
              <input
                checked={replaceConfirmed}
                disabled={props.activeAction !== null}
                onChange={(event) => onReplaceConfirmedChange(event.target.checked)}
                type="checkbox"
              />
              <span>
                <strong>Replace the existing credential.</strong> The current credential will be
                revoked.
              </span>
            </label>
          ) : null}
        </>
      ) : null}
    </ApprovalPage>
  );
}

export default function RunnerEnrollmentPage() {
  const { request, setRequest, view } = useApproval(runnerEnrollment);
  return (
    <RunnerEnrollmentPageView
      {...view}
      enrollment={request}
      replaceConfirmed={request?.replaceConfirmed ?? false}
      onReplaceConfirmedChange={(replaceConfirmed) => {
        if (request) setRequest({ ...request, replaceConfirmed });
      }}
    />
  );
}
