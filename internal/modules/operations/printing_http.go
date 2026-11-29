package operations

import (
	"food-truck-api-go/internal/httpapi"
	"food-truck-api-go/internal/modules/auth"

	"github.com/gofiber/fiber/v3"
)

func (a *Service) printRoutes(r fiber.Router) {
	httpapi.Route(r, "GET", "/public/receipt", 200, a.handlePublicReceipt)
	httpapi.Route(r, "GET", "/printers", 200, a.handlePrinters, a.auth.Require(auth.Managers))
	httpapi.Route(r, "POST", "/printers", 201, a.handleSavePrinter, a.auth.Require(auth.Managers))
	httpapi.Route(r, "PATCH", "/printers/:id", 200, a.handleSavePrinter, a.auth.Require(auth.Managers))
	httpapi.Route(r, "DELETE", "/printers/:id", 200, a.handleDeletePrinter, a.auth.Require(auth.Managers))
	httpapi.Route(r, "POST", "/printers/:id/test", 201, a.handleTestPrinter, a.auth.Require(auth.Managers))
	httpapi.Route(r, "GET", "/printer-agents", 200, a.handleAgents, a.auth.Require(auth.Managers))
	httpapi.Route(r, "POST", "/printer-agents", 201, a.handleSaveAgent, a.auth.Require("ADMIN"))
	httpapi.Route(r, "PATCH", "/printer-agents/:id", 200, a.handleSaveAgent, a.auth.Require("ADMIN"))
	httpapi.Route(r, "POST", "/printer-agents/:id/rotate-token", 201, a.handleRotateAgent, a.auth.Require("ADMIN"))
	httpapi.Route(r, "GET", "/print-jobs", 200, a.handlePrintJobs, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "GET", "/print-jobs/:id", 200, func(c fiber.Ctx) (any, error) {
		return a.findPrintJob(c.Context(), c.Params("id"))
	}, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "GET", "/print-jobs/:id/retry-printers", 200, a.handleRetryPrinters, a.auth.Require(auth.Cashiers))
	httpapi.Route(r, "POST", "/print-jobs/:id/retry", 201, a.handleRetryPrint, a.auth.Require(auth.Cashiers))
	for _, x := range []struct{ path, kind string }{
		{"/orders/:id/print-prebill", "PREBILL"}, {"/orders/:id/print-ticket", "CUSTOMER_TICKET"},
		{"/payments/:id/print-receipt", "PAYMENT_RECEIPT"}, {"/orders/:id/bill-parts/:partId/print-ticket", "PART_TICKET"},
	} {
		httpapi.Route(r, "POST", x.path, 201, func(c fiber.Ctx) (any, error) { return a.handlePrintDocument(c, x.kind) }, a.auth.Require(auth.Cashiers))
	}
	httpapi.Route(r, "POST", "/printer-worker/claim", 201, a.handleClaimPrint)
	httpapi.Route(r, "POST", "/printer-worker/jobs/:id/result", 201, a.handlePrintResult)
}

func (a *Service) handleAgents(c fiber.Ctx) (any, error) {
	return a.agents(c.Context())
}

func (a *Service) handleSaveAgent(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "name", "active")
	if err != nil {
		return nil, err
	}
	return a.saveAgent(c.Context(), b, c.Params("id"))
}

func (a *Service) handleRotateAgent(c fiber.Ctx) (any, error) {
	return a.rotateAgent(c.Context(), c.Params("id"))
}

func (a *Service) handlePrinters(c fiber.Ctx) (any, error) {
	return a.printers(c.Context(), c.Query("purpose"), c.Query("printerAgentId"))
}

func (a *Service) handleSavePrinter(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "name", "purpose", "connectionType", "fallbackEnabled", "host", "port", "systemName", "paperWidth", "printerAgentId", "productionAreaId", "active")
	if err != nil {
		return nil, err
	}
	return a.savePrinter(c.Context(), b, c.Params("id"))
}

func (a *Service) handleDeletePrinter(c fiber.Ctx) (any, error) {
	return a.deletePrinter(c.Context(), c.Params("id"), auth.Current(c).ID)
}

func (a *Service) handleClaimPrint(c fiber.Ctx) (any, error) {
	return a.claimPrint(c.Context(), c.Get("Authorization"))
}

func (a *Service) handlePrintResult(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "attempt", "status", "error", "safeToRetry")
	if err != nil {
		return nil, err
	}
	return a.printResult(c.Context(), b, c.Params("id"), c.Get("Authorization"))
}

func (a *Service) handleRetryPrinters(c fiber.Ctx) (any, error) {
	return a.retryPrinters(c.Context(), c.Params("id"))
}

func (a *Service) handleRetryPrint(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "printerId", "confirmedMissingPaper")
	if err != nil {
		return nil, err
	}
	return a.retryPrint(c.Context(), b, c.Params("id"), auth.Current(c).ID)
}

func (a *Service) handleTestPrinter(c fiber.Ctx) (any, error) {
	b, err := httpapi.Body(c, "message")
	if err != nil {
		return nil, err
	}
	return a.testPrinter(c.Context(), b, c.Params("id"), auth.Current(c).ID)
}

func (a *Service) handlePrintDocument(c fiber.Ctx, kind string) (any, error) {
	keys := []string{"printerId"}
	if kind == "PREBILL" || kind == "PART_TICKET" {
		keys = append(keys, "copyId")
	}
	body, err := httpapi.Body(c, keys...)
	if err != nil {
		return nil, err
	}
	return a.printDocument(c.Context(), body, c.Params("id"), c.Params("partId"), auth.Current(c).ID, kind)
}

func (a *Service) handlePrintJobs(c fiber.Ctx) (any, error) {
	return a.listPrintJobs(c.Context(), httpapi.QueryValues(c))
}

func (a *Service) handlePublicReceipt(c fiber.Ctx) (any, error) {
	c.Set("Cache-Control", "no-store")
	c.Set("X-Robots-Tag", "noindex, nofollow")
	return a.readPublicReceipt(c.Context(), c.Get("Authorization"))
}
