// SPDX-License-Identifier: AGPL-3.0-only

import { useNavigate } from "@tanstack/react-router";
import { Banner } from "../../components/ui";
import { useSession } from "../../session";
import { ChangePasswordForm } from "./ChangePasswordForm";

/** Shown instead of the app while session.user.must_change_password is true. */
export function PasswordRequiredPage() {
  const s = useSession();
  const navigate = useNavigate();
  return (
    <div className="page page--center">
      <div className="page-center__card">
        <div className="page-title">
          <div>
            <h1>Choose a new password</h1>
            <p>You need to change your password before you continue.</p>
          </div>
        </div>
        <section className="panel" aria-labelledby="pr1">
          <div className="panel__head">
            <h2 id="pr1">Password</h2>
          </div>
          <div className="panel__body">
            <ChangePasswordForm
              username={s.user.username}
              submitLabel="Change password and continue"
              notice={
                <Banner tone="warning">
                  This password is also used for SFTP, FTPS and WebDAV.
                </Banner>
              }
              onChanged={() => navigate({ to: "/" })}
            />
          </div>
        </section>
      </div>
    </div>
  );
}
