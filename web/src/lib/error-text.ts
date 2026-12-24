import type { TFunction } from "i18next";
import { ApiError } from "@/lib/http";

/** 把失败原因转成可展示的文字。服务端给出的说明优先于笼统的提示。 */
export function errorText(error: unknown, t: TFunction): string {
	if (!(error instanceof ApiError)) return t("error.network");
	return t(`errorCode.${error.code || "unknown"}`, {
		defaultValue: error.message,
	});
}
