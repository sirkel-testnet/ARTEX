"use client";

import { useEffect, useRef, useState } from "react";

import { useRouter } from "next/navigation";

import { AlertTriangle, ShieldCheck } from "lucide-react";

import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogClose, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { api } from "@/lib/api";
import { auth } from "@/lib/auth";

export default function LoginPage() {
  const router = useRouter();
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [checking, setChecking] = useState(true);
  const [agreed, setAgreed] = useState(false);
  const [termsOpen, setTermsOpen] = useState(false);
  const [readToEnd, setReadToEnd] = useState(false);
  const termsBodyRef = useRef<HTMLDivElement>(null);

  // The user must scroll to the end of the terms (unless they fit without scrolling) before agreeing.
  function handleTermsScroll() {
    const el = termsBodyRef.current;
    if (!el) return;
    if (el.scrollTop + el.clientHeight >= el.scrollHeight - 8) setReadToEnd(true);
  }

  useEffect(() => {
    if (!termsOpen) return;
    // Reset on open and handle content that fits without scrolling.
    setReadToEnd(false);
    const el = termsBodyRef.current;
    if (el && el.scrollHeight <= el.clientHeight + 8) setReadToEnd(true);
  }, [termsOpen]);

  useEffect(() => {
    // Send authenticated users directly to the app (static exports have no middleware to handle this redirect).
    const token = auth.getToken();
    if (token) {
      // localStorage may still have a token after the cookie was cleared. Sync it before
      // starting a fresh request to avoid a server guard or route cache sending the user back here.
      auth.setToken(token);
      window.location.replace("/function/tasks");
      return;
    }
    api
      .authStatus()
      .then(({ initialized }) => {
        if (!initialized) router.replace("/setup");
      })
      .catch(() => setError("Unable to connect to the backend service"))
      .finally(() => setChecking(false));
  }, [router]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!agreed) {
      setError("Please read and agree to the Terms of Use first");
      return;
    }
    setLoading(true);
    setError("");
    try {
      const { token } = await api.login("ARTEX", password);
      auth.setToken(token);
      window.location.replace("/function/tasks");
    } catch {
      setError("Incorrect username or password");
    } finally {
      setLoading(false);
    }
  }

  if (checking) {
    return (
      <div role="status" className="flex min-h-dvh items-center justify-center text-muted-foreground">
        Checking login status...
      </div>
    );
  }

  return (
    <div className="flex h-dvh">
      {/* Left panel */}
      <div className="hidden flex-col items-center justify-center bg-primary p-12 text-center lg:flex lg:w-1/3">
        <div className="relative flex items-center justify-center">
          <div className="absolute size-80 rounded-full border border-primary-foreground/10" />
          <div className="absolute size-60 rounded-full border border-primary-foreground/15" />
          <div className="absolute size-40 rounded-full border border-primary-foreground/20" />
          {/* eslint-disable-next-line @next/next/no-img-element */}
          <img src="/logo.png" alt="ARTEX" width={160} height={160} className="relative brightness-0 invert" />
        </div>
      </div>

      {/* Right panel */}
      <div className="flex w-full items-center justify-center bg-background p-8 lg:w-2/3">
        <div className="w-full max-w-md space-y-10 py-24 lg:py-32">
          <div className="space-y-4 text-center">
            <h2 className="text-2xl font-medium tracking-tight">Sign in</h2>
            <p className="mx-auto max-w-xl text-muted-foreground">Welcome back. Enter your password to continue using ARTEX.</p>
          </div>
          <form onSubmit={handleSubmit} className="flex flex-col gap-4">
            <div className="space-y-1.5">
              <Label htmlFor="username">Username</Label>
              <Input id="username" value="ARTEX" readOnly className="bg-muted text-muted-foreground" />
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="password">Password</Label>
              <Input
                id="password"
                type="password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder="Enter your password"
                autoFocus
                autoComplete="current-password"
              />
            </div>
            <div className="flex items-start gap-2">
              <Checkbox
                id="agree-terms"
                checked={agreed}
                onCheckedChange={(v) => setAgreed(v === true)}
                className="mt-0.5"
              />
              <Label htmlFor="agree-terms" className="text-sm font-normal leading-relaxed text-muted-foreground">
                I have read and agree to the
                <button
                  type="button"
                  onClick={() => setTermsOpen(true)}
                  className="mx-0.5 font-medium text-primary underline-offset-4 hover:underline"
                >
                  Terms of Use
                </button>
              </Label>
            </div>
            {error && <p className="text-sm text-destructive">{error}</p>}
            <Button type="submit" className="w-full" disabled={loading || !password || !agreed}>
              {loading ? "Signing in..." : "Sign in"}
            </Button>
          </form>
        </div>
      </div>

      <Dialog open={termsOpen} onOpenChange={setTermsOpen}>
        <DialogContent className="gap-0 p-0 sm:max-w-2xl">
          <DialogHeader className="flex-row items-center gap-3 border-b px-6 py-4">
            <div className="flex size-10 shrink-0 items-center justify-center rounded-lg bg-primary/10 text-primary">
              <ShieldCheck className="size-5" />
            </div>
            <div className="space-y-0.5">
              <DialogTitle className="text-base">ARTEX Terms of Use and Disclaimer</DialogTitle>
              <p className="text-xs text-muted-foreground">
                Version v1.0 · Effective date: 2026-09-18 · Please read all terms below before signing in
              </p>
            </div>
          </DialogHeader>

          <div
            ref={termsBodyRef}
            onScroll={handleTermsScroll}
            className="max-h-[60vh] space-y-5 overflow-y-auto px-6 py-5 text-sm leading-relaxed text-muted-foreground"
          >
            <p className="rounded-lg border bg-muted/40 p-3 text-foreground/80">
              These Terms of Use and Disclaimer (the “Terms”) constitute an agreement between you and the authors and
              contributors of the ARTEX project regarding your use of this software. Please read and understand all terms
              carefully before use, especially the disclaimers, limitations of liability, and prohibitions highlighted in
              bold or colored blocks.
              <span className="font-medium text-foreground">
                {" "}By downloading, installing, accessing, or otherwise using this software, you confirm that you have
                read, understood, and agree to be bound by these Terms in full.
              </span>
            </p>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">1</span>
                Section 1 · Definitions and Open-Source License
              </h4>
              <p className="pl-7">
                This software (ARTEX) is an open-source program released under the GNU Affero General Public License
                v3.0 (AGPL-3.0). You may use, copy, modify, and distribute it in accordance with that license. Any
                derivative work, including an online service provided to third parties over a network, must also be
                released under AGPL-3.0, and its complete corresponding source code must be made available to users. The
                full AGPL-3.0 terms are provided in the accompanying LICENSE file.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">2</span>
                Section 2 · Permitted Use
              </h4>
              <p className="pl-7">
                This software is intended solely for personal learning, code research, discussion of security principles,
                and technical validation in a local isolated environment that you set up yourself. Appropriate uses
                include learning, academic research, and code review, provided they are non-attack and non-destructive.
                You may not use this software for any other purpose except as expressly permitted in this section.
              </p>
            </section>

            <section className="space-y-2">
              <h4 className="flex items-center gap-2 font-medium text-destructive">
                <span className="flex size-5 items-center justify-center rounded-md bg-destructive/10 text-xs font-semibold text-destructive">3</span>
                <AlertTriangle className="size-4" />
                Section 3 · Prohibited Conduct
              </h4>
              <ul className="ml-7 list-decimal space-y-1.5 rounded-lg border border-destructive/20 bg-destructive/5 p-3 pl-8 text-foreground/80 marker:text-destructive/70">
                <li>Do not scan, probe, exploit, or attack any website, online service, or networked system owned by another person or third party, regardless of authorization or ownership;</li>
                <li>Do not use this software for real-world penetration testing, offensive or defensive operations, red-team or blue-team exercises, or in production environments;</li>
                <li>Do not use this software for unlawful intrusion, data theft, extortion, denial-of-service (DoS/DDoS), or any destructive or criminal activity;</li>
                <li>Do not remove, alter, or bypass any copyright, license, or security notices in this software or its output;</li>
                <li>Do not engage in conduct that violates the laws, regulations, or regulatory requirements of your jurisdiction.</li>
              </ul>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">4</span>
                Section 4 · Intellectual Property
              </h4>
              <p className="pl-7">
                Copyright and other intellectual property rights in this software belong to the project authors and
                contributors, who grant you the corresponding rights within the scope of AGPL-3.0. Except for the rights
                expressly granted by that license, these Terms grant you no other rights, whether express or implied.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">5</span>
                Section 5 · Data and Privacy
              </h4>
              <p className="pl-7">
                This software is a self-hosted open-source program. The authors operate no centralized service and do not
                collect or upload your usage data. You control and are responsible for the legality and security of all
                data you generate, process, or access while using the software. You bear all consequences arising from
                improper data handling.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">6</span>
                Section 6 · Compliance and Legal Responsibility
              </h4>
              <p className="pl-7">
                You are solely responsible for complying with all laws and regulations in your jurisdiction concerning
                cybersecurity, data security, personal information protection, and computer crime (including, in mainland
                China, the Cybersecurity Law, Data Security Law, Personal Information Protection Law, and relevant
                judicial interpretations).
                <span className="font-medium text-foreground">
                  {" "}You alone bear all legal liabilities and consequences arising from your violation of those laws or
                  these Terms. The authors and contributors of this software are not responsible for them.
                </span>
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">7</span>
                Section 7 · Disclaimer and Limitation of Liability
              </h4>
              <p className="pl-7">
                This software is provided “AS IS” and “AS AVAILABLE,” without warranties of any kind, express or implied,
                including warranties of merchantability, fitness for a particular purpose, accuracy, or non-infringement.
                To the fullest extent permitted by applicable law, the authors and contributors are not liable for any
                direct, indirect, incidental, special, or consequential loss resulting from use or inability to use this
                software, regardless of whether it was used properly. This includes, without limitation, data loss, system
                damage, business interruption, lost profits, or legal disputes.
              </p>
            </section>

            <section className="space-y-1.5">
              <h4 className="flex items-center gap-2 font-medium text-foreground">
                <span className="flex size-5 items-center justify-center rounded-md bg-muted text-xs font-semibold text-muted-foreground">8</span>
                Section 8 · Amendments and Interpretation
              </h4>
              <p className="pl-7">
                The authors may update these Terms from time to time to reflect changes in law or the project. Updated
                terms will be released with the project and take effect upon publication. Your continued use of this
                software constitutes acceptance of the revised terms. To the extent permitted by law, the project authors
                have final authority to interpret these Terms. If any provision is found invalid, the remaining
                provisions remain in effect.
              </p>
            </section>
          </div>

          <DialogFooter className="mx-0 mb-0 flex-col items-stretch gap-2 rounded-b-xl px-6 sm:flex-row sm:items-center sm:justify-between">
            <p className="text-xs text-muted-foreground">
              {readToEnd ? "You have read all the terms" : "Scroll to the bottom of the terms to continue"}
            </p>
            <DialogClose asChild>
              <Button
                type="button"
                disabled={!readToEnd}
                onClick={() => {
                  setAgreed(true);
                  setError("");
                }}
              >
                I have read and agree to all terms
              </Button>
            </DialogClose>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
