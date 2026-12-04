import type {
  DeleteAccountRequest,
  MeasurementErasure,
  MeasurementErasureStatus,
} from '@netpulse/api-client';

/** How the owner confirms the deletion of the account. */
export type DeletionProof =
  | { kind: 'password'; password: string }
  | { kind: 'code'; code: string }
  | { kind: 'passkey'; challenge_id: string; credential: unknown };

export interface DeletionChoices {
  immediately: boolean;
  erase: boolean;
}

/** The body of DELETE /me: exactly one proof, and the two choices. */
export function deletionRequest(proof: DeletionProof, choices: DeletionChoices): DeleteAccountRequest {
  const body: DeleteAccountRequest = {
    immediately: choices.immediately,
    erase_measurements: choices.erase,
  };
  switch (proof.kind) {
    case 'password':
      body.password = proof.password;
      break;
    case 'code':
      body.code = proof.code.trim();
      break;
    case 'passkey':
      body.challenge_id = proof.challenge_id;
      body.credential = proof.credential;
      break;
  }
  return body;
}

/** A mailed code has ten letters or digits; spaces and a dash are allowed when typed. */
export function codeComplete(code: string): boolean {
  return code.replace(/[^a-z0-9]/gi, '').length === 10;
}

/** The newest request for the node, or undefined. The list comes newest first. */
export function latestErasure(
  list: readonly MeasurementErasure[] | undefined,
  nodeId: string,
): MeasurementErasure | undefined {
  return list?.find((entry) => entry.node_id === nodeId);
}

/** A request that still runs: a new one would be merged into it. */
export function erasureOpen(status: MeasurementErasureStatus): boolean {
  return status === 'pending' || status === 'running';
}

/** Tables cleared so far, never more than the tables to clear. */
export function erasureProgress(entry: MeasurementErasure): { done: number; total: number } {
  const total = entry.tables.length;
  const done = entry.tables.filter((table) => entry.tables_done.includes(table)).length;
  return { done, total };
}
