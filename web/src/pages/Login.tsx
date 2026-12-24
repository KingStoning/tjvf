import { type FormEvent, useState } from "react";
import { useTranslation } from "react-i18next";
import { Navigate, useLocation } from "react-router-dom";
import { Field } from "@/components/Field";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { useLogin, useSession } from "@/hooks/use-session";
import { errorText } from "@/lib/error-text";

export default function Login() {
	const { t } = useTranslation();
	const { data: session } = useSession();
	const login = useLogin();
	const location = useLocation();
	const [username, setUsername] = useState("");
	const [password, setPassword] = useState("");

	if (session) {
		const from = (location.state as { from?: string } | null)?.from ?? "/";
		return <Navigate to={from} replace />;
	}

	const submit = (event: FormEvent) => {
		event.preventDefault();
		login.mutate(
			{ username: username.trim(), password },
			{ onError: () => setPassword("") },
		);
	};

	return (
		<div className="flex flex-1 items-center justify-center">
			<Card className="w-full max-w-sm">
				<CardContent className="p-6">
					<form onSubmit={submit} className="flex flex-col gap-4">
						<h1 className="text-lg font-semibold">{t("auth.title")}</h1>
						<Field label={t("auth.username")}>
							<Input
								name="username"
								autoComplete="username"
								autoCapitalize="none"
								spellCheck={false}
								required
								maxLength={100}
								value={username}
								onChange={(e) => setUsername(e.target.value)}
							/>
						</Field>
						<Field label={t("auth.password")}>
							<Input
								name="password"
								type="password"
								autoComplete="current-password"
								required
								maxLength={255}
								value={password}
								onChange={(e) => setPassword(e.target.value)}
							/>
						</Field>
						{login.isError && (
							<p
								role="alert"
								className="text-sm text-red-600 dark:text-red-500"
							>
								{errorText(login.error, t)}
							</p>
						)}
						<Button type="submit" disabled={login.isPending}>
							{t(login.isPending ? "auth.submitting" : "auth.submit")}
						</Button>
						<p className="text-xs text-muted-foreground">{t("auth.hint")}</p>
					</form>
				</CardContent>
			</Card>
		</div>
	);
}
