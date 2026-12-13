import { ApprovalPage } from '../components/auth/ApprovalPage';
import { AuthDetailList, AuthNotice, formatAuthTimestamp } from '../components/auth/AuthPageShell';
import {
  type ApprovalFlow,
  type ApprovalViewProps,
  useApproval,
} from '../components/auth/useApproval';
import apiService from '../services/api';
import type { UserLoginAuthorization } from '../types';

const signIn: ApprovalFlow<UserLoginAuthorization> = {
  title: 'Approve Kodelet sign-in',
  requestName: 'sign-in request',
  getPrincipal: () => apiService.getUserLoginPrincipal(),
  lookup: async (code) => (await apiService.submitUserLoginDecision(code, 'lookup')).authorization,
  decide: (request, decision) => apiService.submitUserLoginDecision(request.userCode, decision),
};

interface UserLoginPageViewProps extends ApprovalViewProps {
  authorization: UserLoginAuthorization | null;
}

export function UserLoginPageView({ authorization, ...props }: UserLoginPageViewProps) {
  return (
    <ApprovalPage
      view={props}
      requestName={signIn.requestName}
      requestStatus={authorization?.status}
      entryTitle="Client sign-in"
      entryDescription="Enter the code shown in your Kodelet client."
      codeWarning="Only use a code from your own Kodelet client."
      codeId="user-login-code"
      codeLabel="Sign-in code"
      reviewDescription="Confirm these details match your client."
      approveLabel="Approve sign-in"
      approvedTitle="Sign-in approved"
      deniedTitle="Sign-in denied"
    >
      {authorization ? (
        <>
          <AuthNotice tone="warning">Only approve a sign-in you started.</AuthNotice>
          <AuthDetailList
            items={[
              { label: 'Code', value: authorization.userCode, mono: true },
              { label: 'Client', value: authorization.clientName },
              {
                label: 'Platform',
                value: `${authorization.clientOS}/${authorization.clientArch}`,
                mono: true,
              },
              { label: 'Expires', value: formatAuthTimestamp(authorization.expiresAt) },
            ]}
          />
        </>
      ) : null}
    </ApprovalPage>
  );
}

export default function UserLoginPage() {
  const { request, view } = useApproval(signIn);
  return <UserLoginPageView {...view} authorization={request} />;
}
