import { useEffect, useState } from 'react';
import type { ApprovalStatus, AuthPrincipal } from '../../types';

type Decision = 'approve' | 'deny';

export interface ApprovalFlow<Request> {
  title: string;
  requestName: string;
  getPrincipal: () => Promise<AuthPrincipal>;
  lookup: (code: string) => Promise<Request | undefined>;
  decide: (
    request: Request,
    decision: Decision
  ) => Promise<{ status: ApprovalStatus; message?: string }>;
}

export interface ApprovalViewProps {
  principal: AuthPrincipal | null;
  principalLoading: boolean;
  userCode: string;
  completionStatus: ApprovalStatus | null;
  message: string;
  error: string;
  activeAction: 'lookup' | Decision | null;
  onUserCodeChange: (value: string) => void;
  onLookup: (code: string) => void;
  onDecision: (decision: Decision) => void;
  onReset: () => void;
}

export function statusCopy(name: string, status: ApprovalStatus): string {
  switch (status) {
    case 'approved':
      return `This ${name} has already been approved.`;
    case 'denied':
      return `This ${name} has been denied.`;
    case 'expired':
      return `This ${name} has expired.`;
    default:
      return '';
  }
}

export function useApproval<Request>(flow: ApprovalFlow<Request>) {
  const [principal, setPrincipal] = useState<AuthPrincipal | null>(null);
  const [principalLoading, setPrincipalLoading] = useState(true);
  const [userCode, setUserCode] = useState('');
  const [request, setRequest] = useState<Request | null>(null);
  const [completionStatus, setCompletionStatus] = useState<ApprovalStatus | null>(null);
  const [message, setMessage] = useState('');
  const [error, setError] = useState('');
  const [activeAction, setActiveAction] = useState<ApprovalViewProps['activeAction']>(null);

  useEffect(() => {
    const previousTitle = document.title;
    document.title = flow.title;
    let active = true;
    flow
      .getPrincipal()
      .then((value) => {
        if (active) setPrincipal(value);
      })
      .catch((loadError: Error) => {
        if (active) setError(loadError.message || 'Unable to verify the current session.');
      })
      .finally(() => {
        if (active) setPrincipalLoading(false);
      });
    return () => {
      active = false;
      document.title = previousTitle;
    };
  }, [flow]);

  const reset = () => {
    setRequest(null);
    setCompletionStatus(null);
    setMessage('');
    setError('');
    setUserCode('');
  };

  const handleError = (cause: unknown, action: 'lookup' | 'decision') => {
    const status =
      typeof cause === 'object' && cause && 'status' in cause ? Number(cause.status) : 0;
    const accessDenied = status === 401 || status === 403;
    if (accessDenied) setPrincipal(null);
    if (action === 'decision' && (accessDenied || status === 404 || status === 409)) reset();
    if (action === 'lookup' && status === 404) {
      setError('Code not found.');
    } else if (cause instanceof Error) {
      setError(cause.message);
    } else {
      setError(
        action === 'lookup'
          ? `Unable to find that ${flow.requestName}.`
          : `Unable to process the ${flow.requestName}.`
      );
    }
  };

  const lookup = async (code: string) => {
    setUserCode(code);
    setActiveAction('lookup');
    setError('');
    setMessage('');
    try {
      const details = await flow.lookup(code);
      if (!details) throw new Error(`The ${flow.requestName} details were unavailable.`);
      setRequest(details);
    } catch (cause) {
      handleError(cause, 'lookup');
    } finally {
      setActiveAction(null);
    }
  };

  const decide = async (decision: Decision) => {
    if (!request) return;
    setActiveAction(decision);
    setError('');
    try {
      const response = await flow.decide(request, decision);
      setRequest(null);
      setCompletionStatus(response.status);
      setMessage(response.message || statusCopy(flow.requestName, response.status));
    } catch (cause) {
      handleError(cause, 'decision');
    } finally {
      setActiveAction(null);
    }
  };

  const view: ApprovalViewProps = {
    principal,
    principalLoading,
    userCode,
    completionStatus,
    message,
    error,
    activeAction,
    onUserCodeChange(value) {
      setUserCode(value);
      setError('');
    },
    onLookup: lookup,
    onDecision: decide,
    onReset: reset,
  };
  return { request, setRequest, view };
}
