// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { useTranslation } from "react-i18next";
import { PillTabs } from "@/components/PillTabs";
import { HISTORY_RANGES, type HistoryRange } from "@/types/api";

export function PeriodSelector({
	range,
	onRangeChange,
}: {
	range: HistoryRange;
	onRangeChange: (range: HistoryRange) => void;
}) {
	const { t } = useTranslation();
	return (
		<PillTabs
			variant="period"
			className="mb-3 -mt-3 sm:-mt-5"
			label={t("chart.range")}
			tabs={HISTORY_RANGES}
			currentTab={range}
			setCurrentTab={onRangeChange}
			renderTab={(value) => t(`chart.ranges.${value}`)}
		/>
	);
}
