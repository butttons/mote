import { Data } from "effect";

export class UnauthorizedError extends Data.TaggedError("UnauthorizedError")<{
  message?: string;
}> {}

export class NotFoundError extends Data.TaggedError("NotFoundError")<{
  resource: string;
  id: string;
  message?: string;
}> {}

export class ValidationError extends Data.TaggedError("ValidationError")<{
  message: string;
  cause?: unknown;
}> {}

export class StorageError extends Data.TaggedError("StorageError")<{
  operation: string;
  message?: string;
  cause?: unknown;
}> {}

export type AppError =
  | UnauthorizedError
  | NotFoundError
  | ValidationError
  | StorageError;

export const errorStatus = (error: AppError): number => {
  switch (error._tag) {
    case "UnauthorizedError":
      return 401;
    case "NotFoundError":
      return 404;
    case "ValidationError":
      return 400;
    case "StorageError":
      return 500;
  }
};

export const errorMessage = (error: AppError): string => {
  switch (error._tag) {
    case "NotFoundError":
      return error.message ?? `${error.resource} not found`;
    case "StorageError":
      return error.message ?? "Storage operation failed";
    default:
      return error.message ?? error._tag;
  }
};
