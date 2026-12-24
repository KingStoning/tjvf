// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { cn } from "@/lib/utils";

// Shared critical styles live in index.html so these placeholders also render
// before the application bundle arrives on a direct /server/:id visit.
const ROWS = [
	[48, 70, 48, 48, 150],
	[190, 100],
];

export function ServerDetailChartLoading() {
	const { t } = useTranslation();
	return (
		<div
			role="status"
			aria-label={t("loading")}
			aria-busy="true"
			className="detail-skeleton detail-chart-loading"
		>
			<div aria-hidden="true">
				<div className="detail-period">
					<span className="detail-bar" />
				</div>
				<div className="detail-chart-grid">
					{[0, 1, 2, 3, 4].map((index) => (
						<div
							key={index}
							className={cn(
								"detail-chart-card",
								index === 3 && "detail-chart-wide",
							)}
						>
							<div className="detail-chart-title">
								<span className="detail-bar" />
								<span className="detail-bar" />
							</div>
							<div className="detail-chart-plot">
								{[0, 1, 2].map((tick) => (
									<div key={tick} className="detail-chart-tick">
										<span className="detail-bar" />
										<i />
									</div>
								))}
								<div className="detail-chart-axis">
									{[0, 1, 2].map((tick) => (
										<span key={tick} className="detail-bar" />
									))}
								</div>
								<span className="detail-chart-spinner" />
							</div>
						</div>
					))}
				</div>
			</div>
		</div>
	);
}

export function ServerDetailLoading() {
	const navigate = useNavigate();
	const { t } = useTranslation();
	return (
		<div className="detail-skeleton detail-summary" aria-busy="true">
			<button
				type="button"
				aria-label={t("error.backToHome")}
				onClick={() => navigate("/")}
				className="detail-name"
			>
				<svg
					aria-hidden="true"
					width="20"
					height="20"
					viewBox="0 0 24 24"
					fill="none"
					stroke="currentColor"
					strokeWidth="2"
				>
					<path d="m14 6-6 6 6 6" />
				</svg>
				<span aria-hidden="true" className="detail-bar" />
			</button>
			<div aria-hidden="true" className="detail-metrics">
				{ROWS.map((widths, row) => (
					<div key={row} className="detail-metric-row">
						{widths.map((width, index) => (
							<div key={index} className="detail-metric" style={{ width }}>
								<span className="detail-bar" />
								<span className="detail-bar" />
							</div>
						))}
					</div>
				))}
			</div>
		</div>
	);
}

export function ServerDetailPageLoading() {
	return (
		<div className="detail-skeleton detail-page server-info">
			<ServerDetailLoading />
			<div aria-hidden="true" className="detail-tabs">
				<i />
				<span className="detail-bar" />
				<i />
			</div>
			<ServerDetailChartLoading />
		</div>
	);
}
