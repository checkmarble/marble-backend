import { Sql } from "postgres";
import { API_KEY } from "./marble/setup";
import { waitFor } from "./marble/utils";

export const testOutgoingContinuousMonitoring = async (
	sql: Sql,
	apiUrl: string,
	configId: string,
) => {
	let ingestion = await fetch(
		`${apiUrl}/v1/ingest/users?monitor=true&monitoring_config_id=${configId}`,
		{
			method: "POST",
			headers: { "x-api-key": API_KEY },
			body: JSON.stringify({
				object_id: "anything",
				updated_at: new Date().toISOString(),
				name: "Charles de Courson",
			}),
		},
	);

	expect(ingestion.status).toBe(201);

	const foundCase = await waitFor(
		"outgoing continuous screening case",
		async () => {
			const [row] = await sql`
				select type, name from cases
				where type = 'continuous_screening' and name = 'Charles de Courson'
			`;

			return row;
		},
		25 * 1000,
	);

	expect(foundCase.type).toBe("continuous_screening");
	expect(foundCase.name).toBe("Charles de Courson");
};
