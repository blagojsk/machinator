package web

import (
	"errors"
	"net/http"
	"strings"

	"github.com/blagojsk/machinator/v2/internal/hub"
	"github.com/blagojsk/machinator/v2/internal/hub/store"
)

// The dashboard's hosted-mode pages: the sign-up a visitor arrives at with no
// account at all, and the billing page an owner manages their plan from. Both
// are registered only when the hub was started hosted -- on a self-hosted hub
// the paths are 404, because nothing put them on the mux.

// signupPage is what "/signup" renders. Every field the visitor typed comes
// back with the form, so a taken organization name does not cost them the
// three fields that were fine.
type signupPage struct {
	page
	Email            string
	Name             string
	OrganizationName string
	Error            string
}

// handleSignupForm serves GET /signup. A visitor who is already signed in is
// sent to the fleet: they have an organization, and a second one is `org add`
// and not a second account.
func (s *server) handleSignupForm(w http.ResponseWriter, r *http.Request) {
	if _, err := s.svc.Viewer(r.Context(), cookieValue(r, sessionCookie), ""); err == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, "signup", signupPage{page: page{Nav: "signup", Version: s.version}})
}

// handleSignup serves POST /signup: one user, one organization, one owner
// membership and a session, or the form again with the reason.
//
// It is rate-limited the way /login is, by email and by address, and for the
// same reason turned around: an unlimited sign-up form is how a hub acquires
// ten thousand organizations nobody asked for.
func (s *server) handleSignup(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.renderSignupError(w, signupPage{}, http.StatusBadRequest, "could not read the form")
		return
	}
	form := signupPage{
		page:             page{Nav: "signup", Version: s.version},
		Email:            strings.TrimSpace(strings.ToLower(r.PostFormValue("email"))),
		Name:             strings.TrimSpace(r.PostFormValue("name")),
		OrganizationName: strings.TrimSpace(r.PostFormValue("organization")),
	}
	password := r.PostFormValue("password")
	addr := clientAddr(r, s.trusted)
	if !s.signups.Allow("email:"+form.Email) || !s.signups.Allow("ip:"+addr) {
		s.renderSignupError(w, form, http.StatusTooManyRequests, "too many attempts; wait a while and try again")
		return
	}
	switch {
	case form.Email == "":
		s.renderSignupError(w, form, http.StatusBadRequest, "an email address is required")
		return
	case form.OrganizationName == "":
		s.renderSignupError(w, form, http.StatusBadRequest, "an organization name is required")
		return
	case len(password) < minPasswordLength:
		s.renderSignupError(w, form, http.StatusBadRequest, "the password needs at least 12 characters")
		return
	}

	result, err := s.svc.SignUp(r.Context(), store.NewSignUp{
		Email:            form.Email,
		Name:             form.Name,
		Password:         password,
		OrganizationName: form.OrganizationName,
	}, addr, r.UserAgent())
	switch {
	case errors.Is(err, store.ErrEmailTaken):
		s.renderSignupError(w, form, http.StatusConflict, "that email already has an account; sign in instead")
		return
	case errors.Is(err, store.ErrOrganizationTaken):
		s.renderSignupError(w, form, http.StatusConflict, "that organization name is taken; pick another")
		return
	case err != nil:
		s.serverError(w, err)
		return
	}
	s.finishPassword(w, r, result)
}

// minPasswordLength is the one rule a chosen password has to meet. Length is
// the only requirement worth enforcing -- a composition rule buys less than
// four more characters do -- and 12 is what a hub that hashes with 600 000
// PBKDF2 iterations needs in front of it.
const minPasswordLength = 12

// renderSignupError redraws the form with its message and the status that
// says why. Nothing here reveals whether an address has an account: a taken
// email is a fact the visitor already knows if it is theirs, and the sign-in
// page is the answer either way.
func (s *server) renderSignupError(w http.ResponseWriter, form signupPage, status int, message string) {
	form.page = page{Nav: "signup", Version: s.version}
	form.Error = message
	s.renderStatus(w, status, "signup", form)
}

// billingPage is what "/settings/billing" renders.
type billingPage struct {
	page
	hub.BillingView
	// Checkout is the ?checkout= a provider sent the buyer back with:
	// "success" or "cancelled". The page says what it means; the subscription
	// itself is whatever the webhook has already recorded, because a browser
	// coming back is not evidence that a payment happened.
	Checkout string
}

// handleBilling serves GET /settings/billing: the plan, what it allows
// against what is used, the subscription behind it and the plans on offer.
func (s *server) handleBilling(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	view, err := s.svc.Billing(r.Context(), viewer)
	if err != nil {
		s.billingError(w, viewer, err)
		return
	}
	s.render(w, "billing", billingPage{
		page:        page{Nav: "billing", Version: s.version, Viewer: viewer},
		BillingView: view,
		Checkout:    r.URL.Query().Get("checkout"),
	})
}

// handleCheckout serves POST /settings/billing/checkout: it starts a checkout
// for the plan the button named and sends the browser to the provider.
//
// The return URLs are built from this request's own host, which is what the
// visitor reached the dashboard on and therefore the address the provider can
// send them back to. There is no configured base URL to get wrong.
func (s *server) handleCheckout(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	base := baseURL(r)
	url, err := s.svc.StartCheckout(r.Context(), viewer, r.PostFormValue("plan"),
		base+"/settings/billing?checkout=success", base+"/settings/billing?checkout=cancelled")
	if err != nil {
		s.billingError(w, viewer, err)
		return
	}
	http.Redirect(w, r, url, http.StatusSeeOther)
}

// handleCancelSubscription serves POST /settings/billing/cancel: billing
// stops at the end of the period already paid for, and the page says so.
func (s *server) handleCancelSubscription(w http.ResponseWriter, r *http.Request) {
	viewer := viewerFrom(r.Context())
	if err := s.svc.CancelSubscription(r.Context(), viewer); err != nil {
		s.billingError(w, viewer, err)
		return
	}
	http.Redirect(w, r, "/settings/billing?checkout=cancelling", http.StatusSeeOther)
}

// billingError answers what the billing pages can fail with. A viewer without
// the role gets a 403 page rather than a 404: the page exists, they know it
// exists, and there is nothing here to keep secret by pretending otherwise --
// unlike a resource in another organization, which is not theirs to know
// about at all. Everything else is the provider's failure, and the visitor is
// told that much and no more.
func (s *server) billingError(w http.ResponseWriter, viewer hub.Viewer, err error) {
	if errors.Is(err, hub.ErrForbidden) {
		s.renderStatus(w, http.StatusForbidden, "message", messagePage{
			page:    page{Nav: "billing", Version: s.version, Viewer: viewer},
			Title:   "Billing",
			Heading: "Not yours to see",
			Body:    "Billing is for an organization's owners and admins.",
		})
		return
	}
	// A plan that is not above the current one is the visitor's own mistake
	// and not the provider's failure, so it says which rather than reporting
	// a gateway that answered perfectly well.
	if errors.Is(err, hub.ErrNotAnUpgrade) {
		s.renderStatus(w, http.StatusBadRequest, "message", messagePage{
			page:    page{Nav: "billing", Version: s.version, Viewer: viewer},
			Title:   "Billing",
			Heading: "That plan is not an upgrade",
			Body:    "A checkout buys a bigger plan. Nothing has been charged.",
		})
		return
	}
	s.log.Error("web: billing", "error", err)
	s.renderStatus(w, http.StatusBadGateway, "message", messagePage{
		page:    page{Nav: "billing", Version: s.version, Viewer: viewer},
		Title:   "Billing",
		Heading: "The payment provider could not be reached",
		Body:    "Nothing has been charged. Try again in a moment.",
	})
}

// messagePage is the dashboard's shape for a page that is one sentence: a
// refusal, or an outcome with nothing to table.
type messagePage struct {
	page
	Title   string
	Heading string
	Body    string
}

// baseURL is the absolute address this request reached the dashboard on, for
// the return URLs a provider redirects a buyer to. The scheme comes from the
// same X-Forwarded-Proto the session cookie's Secure flag trusts, and for the
// same reason: the hub itself listens on plain HTTP and only the proxy in
// front of it knows.
func baseURL(r *http.Request) string {
	scheme := "http"
	if isTLS(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
