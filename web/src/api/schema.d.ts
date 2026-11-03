// src/api/schema.d.ts
// Hand-written minimal contract types (snake_case, mirrors api/openapi.yaml).
// Replace via `npm run codegen` (openapi-typescript) when spec evolves — CI checks drift.
// Assumptions: Fiber backend at /api/v1, JWT in memory + refresh cookie, ETag/If-Match, SSE ticket flow.

export interface components {
  schemas: {
    Role: 'operator' | 'analyst' | 'manager' | 'admin';
    DocType: 'contract' | 'application' | 'conclusion' | 'correspondence' | 'other';
    DocumentStatus:
      | 'uploaded'
      | 'ocr_done'
      | 'classified'
      | 'extracted'
      | 'in_review'
      | 'approved'
      | 'indexed'
      | 'failed';
    BatchStatus: 'open' | 'processing' | 'completed' | 'completed_with_errors';
    Outcome: 'recognized' | 'rejected' | 'not_considered' | 'other';
    FieldStatus: 'extracted' | 'low_confidence' | 'missing' | 'corrected' | 'confirmed';

    Problem: {
      status: number;
      code: string;
      title: string;
      detail?: string;
      request_id?: string;
      details?: Record<string, unknown>;
      errors?: Array<{ field?: string; code?: string; message?: string }>;
    };

    TokenResponse: {
      access_token: string;
      token_type: 'Bearer';
      expires_in: number;
      user?: components['schemas']['User'];
    };

    User: {
      id: string;
      login: string;
      full_name?: string | null;
      role: components['schemas']['Role'];
      scopes: string[];
      provider?: 'local' | 'ldap';
      status?: 'active' | 'blocked';
      last_login_at?: string | null;
    };

    Batch: {
      id: string;
      name: string;
      status: components['schemas']['BatchStatus'];
      schema_id?: string | null;
      progress?: {
        documents_total: number;
        by_status: Record<string, number>;
      };
      created_by?: string;
      created_at: string;
      updated_at?: string;
    };

    UploadFile: {
      client_ref: string;
      filename: string;
      size: number;
      content_type: 'application/pdf' | 'image/jpeg' | 'image/png' | 'image/tiff';
      sha256: string;
    };

    UploadTicket: {
      client_ref?: string;
      upload_id: string;
      method?: 'PUT';
      url: string;
      headers?: Record<string, string>;
      expires_at?: string;
      duplicate_of?: string | null;
    };

    UploadCompleteResponse: {
      accepted?: number;
      rejected?: Array<{ upload_id: string; code: string }>;
      documents_created?: number;
      batch?: components['schemas']['Batch'];
    };

    DocumentSummary: {
      id: string;
      batch_id?: string;
      case_id?: string | null;
      title: string;
      doc_type?: components['schemas']['DocType'];
      status: components['schemas']['DocumentStatus'];
      page_count?: number;
      overall_confidence?: number | null;
      created_at: string;
    };

    Document: components['schemas']['DocumentSummary'] & {
      doc_type_confidence?: number;
      sha256?: string;
      files?: Array<{ filename: string; size: number; download_url: string }>;
      pipeline?: Array<{
        step: 'preprocess' | 'ocr' | 'classify' | 'extract';
        status: 'queued' | 'running' | 'done' | 'failed';
        finished_at?: string | null;
        error?: string | null;
      }>;
      review_task_id?: string | null;
    };

    DocumentPage: {
      page_no: number;
      image_url: string;
      width: number;
      height: number;
      ocr_confidence?: number;
      lines: Array<{
        id: string;
        text: string;
        bbox: [number, number, number, number];
        confidence: number;
      }>;
    };

    Extraction: {
      id: string;
      document_id: string;
      schema?: { id: string; name: string; version: number };
      model?: string;
      overall_confidence: number;
      status: 'pending_review' | 'approved' | 'auto_approved';
      fields: Record<
        string,
        {
          value: unknown;
          confidence: number;
          status: components['schemas']['FieldStatus'];
          source?: {
            page_no: number;
            line_ids: string[];
            quote: string;
          } | null;
        }
      >;
      created_at?: string;
    };

    ReviewTask: {
      id: string;
      document_id: string;
      extraction_id: string;
      reasons?: string[];
      status: 'open' | 'claimed' | 'done';
      assignee_id?: string | null;
      lease_expires_at?: string | null;
      overall_confidence: number;
      created_at: string;
    };

    CaseSummary: {
      id: string;
      case_number: string;
      filed_at: string;
      applicant?: { name: string; bin?: string | null };
      counterparty?: { name: string; bin?: string | null };
      contract?: { number: string; date: string; subject: string };
      circumstance?: string;
      outcome?: components['schemas']['Outcome'];
      documents_count?: number;
      completeness?: number;
    };

    Case: components['schemas']['CaseSummary'] & {
      fields?: Record<
        string,
        {
          value: unknown;
          source_document_id: string;
          page_no: number;
          status: components['schemas']['FieldStatus'];
        }
      >;
      documents?: components['schemas']['DocumentSummary'][];
      updated_at?: string;
    };

    SearchHit: {
      type: 'case' | 'page';
      case_id?: string;
      document_id?: string;
      page_no?: number;
      score?: number;
      highlight: string;
    };

    Export: {
      id: string;
      status: 'queued' | 'running' | 'ready' | 'failed';
      rows?: number;
      download_url?: string | null;
      expires_at?: string | null;
    };

    StatsSummary: {
      period?: { from: string; to: string };
      totals?: Record<string, number>;
      by_period?: Array<Record<string, unknown>>;
      top_counterparties?: Array<{ name: string; cases: number }>;
      top_circumstances?: Array<{ circumstance: string; cases: number }>;
      pipeline?: Record<string, number>;
    };

    ExtractionSchema: {
      id: string;
      name: string;
      version: number;
      is_active: boolean;
      description?: string;
      doc_types?: string[];
      confidence_threshold?: number;
      required_fields?: string[];
      json_schema?: Record<string, unknown>;
      field_hints?: Record<string, string>;
      created_at: string;
    };

    AuditEntry: {
      id: number;
      at: string;
      actor?: { id: string; login: string };
      action: string;
      entity: string;
      entity_id: string;
      diff?: Record<string, unknown>;
      ip?: string;
    };
  };
}

// Loose paths map — full codegen replaces this with exact operations.
// Kept loose so `createClient<paths>` compiles without regenerating on every spec tweak.
export interface paths {
  [path: string]: {
    [method: string]: unknown;
  };
}

export type TokenResponse = components['schemas']['TokenResponse'];
export type User = components['schemas']['User'];
export type Batch = components['schemas']['Batch'];
export type DocumentSummary = components['schemas']['DocumentSummary'];
export type ReviewTask = components['schemas']['ReviewTask'];
export type CaseSummary = components['schemas']['CaseSummary'];
export type Problem = components['schemas']['Problem'];
