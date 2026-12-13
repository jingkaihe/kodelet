import type { ReactNode } from 'react';
import type { ApprovalStatus } from '../../types';
import { ApprovalCodeForm, AuthNotice, AuthPageShell } from './AuthPageShell';
import { type ApprovalViewProps, statusCopy } from './useApproval';

interface ApprovalPageProps {
  view: ApprovalViewProps;
  requestName: string;
  requestStatus?: ApprovalStatus;
  entryTitle: string;
  entryDescription: string;
  codeWarning: string;
  codeId: string;
  codeLabel: string;
  reviewDescription: string;
  approveLabel: string;
  approveDisabled?: boolean;
  approvedTitle: string;
  deniedTitle: string;
  children: ReactNode;
}

export function ApprovalPage({
  view,
  requestStatus,
  approveDisabled,
  children,
  ...copy
}: ApprovalPageProps) {
  const { principal, error, message, activeAction, completionStatus } = view;
  const busy = activeAction !== null;
  const requestStatusCopy = requestStatus ? statusCopy(copy.requestName, requestStatus) : '';
  const pageTitle = requestStatus
    ? copy.approveLabel
    : completionStatus === 'approved'
      ? copy.approvedTitle
      : completionStatus === 'denied'
        ? copy.deniedTitle
        : copy.entryTitle;
  const pageDescription = requestStatus
    ? copy.reviewDescription
    : completionStatus
      ? undefined
      : copy.entryDescription;

  return (
    <AuthPageShell
      description={pageDescription}
      principal={principal}
      principalLoading={view.principalLoading}
      title={pageTitle}
    >
      {error ? <AuthNotice tone="error">{error}</AuthNotice> : null}
      {message ? (
        <AuthNotice tone={completionStatus === 'approved' ? 'success' : 'info'}>
          {message}
        </AuthNotice>
      ) : null}

      {principal && !requestStatus && !completionStatus ? (
        <>
          {!error ? <AuthNotice tone="warning">{copy.codeWarning}</AuthNotice> : null}
          <ApprovalCodeForm
            busy={busy}
            id={copy.codeId}
            label={copy.codeLabel}
            onChange={view.onUserCodeChange}
            onSubmit={view.onLookup}
            value={view.userCode}
          />
        </>
      ) : null}

      {principal && requestStatus ? (
        <div className="auth-request-review">
          {children}
          {requestStatusCopy ? <AuthNotice tone="info">{requestStatusCopy}</AuthNotice> : null}
          <div className="auth-decision-actions">
            <button
              className="auth-secondary-button"
              disabled={busy}
              onClick={view.onReset}
              type="button"
            >
              Use a different code
            </button>
            {requestStatus === 'pending' ? (
              <div className="auth-decision-primary-actions">
                <button
                  className="auth-danger-button"
                  disabled={busy}
                  onClick={() => view.onDecision('deny')}
                  type="button"
                >
                  {activeAction === 'deny' ? 'Denying…' : 'Deny'}
                </button>
                <button
                  className="auth-primary-button"
                  disabled={busy || approveDisabled}
                  onClick={() => view.onDecision('approve')}
                  type="button"
                >
                  {activeAction === 'approve' ? 'Approving…' : copy.approveLabel}
                </button>
              </div>
            ) : null}
          </div>
        </div>
      ) : null}

      {completionStatus ? (
        <div className="auth-completion-actions">
          <a className="auth-secondary-button" href="/">
            Return to Kodelet
          </a>
        </div>
      ) : null}
    </AuthPageShell>
  );
}
