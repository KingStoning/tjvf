// 修改自 nezha-dash v2.7.1（Apache-2.0），改动说明见 MODIFICATIONS.md。
import { Progress } from "@/components/ui/progress";

/** 旁边总有同一数值的文字，进度条不重复朗读。 */
export default function ServerUsageBar({ value }: { value: number }) {
	return (
		<Progress
			aria-hidden="true"
			value={Math.min(100, Math.max(0, value))}
			indicatorClassName={
				value > 90
					? "bg-red-500"
					: value > 70
						? "bg-orange-400"
						: "bg-green-500"
			}
			className={"h-[3px] rounded-sm"}
		/>
	);
}
