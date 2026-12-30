import { Sql } from "postgres";
import { API_KEY } from "./marble/setup";
import { StartedNetwork, StartedTestContainer } from "testcontainers";
import { uploadDelta } from "./marble/catalog";
import { DEFAULT_MANIFEST, triggerIndexing } from "./marble/screening";
import { waitFor } from "./marble/utils";

export const testIncomingContinuousMonitoring = async (
	network: StartedNetwork,
	sql: Sql,
	s3: StartedTestContainer,
	motiva: StartedTestContainer,
	apiUrl: string,
	configId: string,
) => {
	let ingestion = await fetch(
		`${apiUrl}/v1/ingest/users?monitor=true&monitoring_config_id=${configId}`,
		{
			method: "POST",
			headers: { "x-api-key": API_KEY },
			body: JSON.stringify({
				object_id: "chervieu",
				updated_at: new Date().toISOString(),
				name: "Céline Hervieu",
			}),
		},
	);

	expect(ingestion.status).toBe(201);

	await waitFor(
		"monitored object to be written to a dataset file",
		async () => {
			const [row] = await sql`
				select id from continuous_screening_delta_tracks
				where object_id = 'chervieu' and dataset_file_id is not null
			`;

			return row;
		},
		60 * 1000,
	);

	const manifest = {
		catalogs: [
			{
				url: "http://api:8080/screening-indexer/catalogs",
				resource_name: "entities.ftm.json",
				auth_token: "authtoken",
			},
			...DEFAULT_MANIFEST.catalogs,
		],
	};

	await uploadDelta(network, s3);
	await triggerIndexing(network, manifest);

	await motiva.copyContentToContainer([
		{
			target: "/manifest.json",
			content: JSON.stringify(manifest),
		},
	]);

	await motiva.restart();

	const foundCase = await waitFor(
		"incoming continuous screening case",
		async () => {
			const [row] = await sql`
				select type, name, status from cases
				where type = 'continuous_screening' and name = 'Céline Hervieu'
			`;

			return row;
		},
		120 * 1000,
	);

	expect(foundCase.type).toBe("continuous_screening");
	expect(foundCase.name).toBe("Céline Hervieu");
	expect(foundCase.status).toBe("pending");
};
