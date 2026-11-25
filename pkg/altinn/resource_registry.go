package altinn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/kartverket/altinnator/pkg/altinn/auth"
)

const (
	resourcePath           = "/resourceregistry/api/v1/resource"
	maskinportenSchemaType = "MaskinportenSchema"
	maskinportenScopeType  = "MaskinportenScope"
)

// Altinn's rule for an identifier. Altinn gets it in the path, so it also keeps "/" and ".." out of the URL
var resourceIDPattern = regexp.MustCompile(`^[a-z0-9_-]{4,}$`)

// Altinn's own routes next to the resources, which win over a resource with the same id
var fixedRoutes = []string{"resourcelist", "export", "search", "updated", "changes", "orgs"}

var (
	ErrNotFound = errors.New("not found in Altinn")
	ErrTaken    = errors.New("taken by another resource in Altinn")
	ErrRejected = errors.New("rejected by Altinn")
)

type ResourceRegistry interface {
	GetMaskinportenSchema(ctx context.Context, id string) (*MaskinportenSchema, error)
	SetMaskinportenSchemaPolicy(ctx context.Context, id string) error
}

type AccessTokenProvider interface {
	Token(ctx context.Context) (auth.Token, error)
	// Refused is told when Altinn refuses token, so the next call does not get it again.
	Refused(token auth.Token)
}

type MaskinportenSchema struct {
	ResourceID            string
	Scopes                []string
	Title                 MultilingualText
	Description           MultilingualText
	DelegationDescription MultilingualText
	Homepage              string
	ContactPoints         []ContactPoint
	Keywords              []Keyword
	Status                string
}

type MaskinportenSchemaContent struct {
	Scopes                []string
	Title                 MultilingualText
	Description           MultilingualText
	DelegationDescription MultilingualText
	Homepage              string
	ContactPoints         []ContactPoint
	Keywords              []Keyword
}

type MultilingualText struct {
	En string `json:"en"`
	Nb string `json:"nb"`
	Nn string `json:"nn"`
}

type ContactPoint struct {
	Category    string `json:"category"`
	Email       string `json:"email"`
	Telephone   string `json:"telephone"`
	ContactPage string `json:"contactPage"`
}

type Keyword struct {
	Word     string `json:"word"`
	Language string `json:"language"`
}

type Client struct {
	baseURL       string
	httpClient    *http.Client
	orgNumber     string
	tokenProvider AccessTokenProvider
}

var _ ResourceRegistry = (*Client)(nil)

func NewClient(baseURL string, httpClient *http.Client, orgNumber string, tokenProvider AccessTokenProvider) *Client {
	return &Client{baseURL: baseURL, httpClient: httpClient, orgNumber: orgNumber, tokenProvider: tokenProvider}
}

// GetMaskinportenSchema fails with ErrNotFound when Altinn has no resource with this id, and with ErrTaken when the
// resource with this id is of another type or owned by another organisation.
func (c *Client) GetMaskinportenSchema(ctx context.Context, id string) (*MaskinportenSchema, error) {
	r, err := c.getOwnedMaskinportenSchema(ctx, id)
	if err != nil {
		return nil, err
	}
	return r.toMaskinportenSchema(id), nil
}

func (c *Client) getOwnedMaskinportenSchema(ctx context.Context, id string) (*resource, error) {
	r, err := c.getResource(ctx, id)
	if err != nil {
		return nil, err
	}
	if r.ResourceType != maskinportenSchemaType || r.HasCompetentAuthority.Organization != c.orgNumber {
		return nil, fmt.Errorf("resource %s is a %s owned by %s: %w",
			id, r.ResourceType, r.HasCompetentAuthority.Organization, ErrTaken)
	}
	return r, nil
}

// SetMaskinportenSchemaPolicy gives the MaskinportenSchema the policy every MaskinportenSchema gets, in place of any
// policy it has. Like GetMaskinportenSchema, it fails with ErrNotFound or ErrTaken, and changes nothing, when the
// organisation has no MaskinportenSchema with this id.
func (c *Client) SetMaskinportenSchemaPolicy(ctx context.Context, id string) error {
	if c.tokenProvider == nil {
		return errors.New("setting a policy needs an AccessTokenProvider")
	}
	// Altinn's policy endpoint doesn't check the type, so this keeps the policy off the organisation's other resources
	if _, err := c.getOwnedMaskinportenSchema(ctx, id); err != nil {
		return err
	}

	policyURL, err := url.JoinPath(c.baseURL, resourcePath, id, "policy")
	if err != nil {
		return fmt.Errorf("building the policy URL of resource %s: %w", id, err)
	}
	body, contentType, err := policyForm(maskinportenSchemaPolicy(id))
	if err != nil {
		return fmt.Errorf("building the policy of resource %s: %w", id, err)
	}
	if err := c.write(ctx, http.MethodPut, policyURL, contentType, body, http.StatusCreated); err != nil {
		return fmt.Errorf("setting the policy of resource %s in Altinn: %w", id, err)
	}
	return nil
}

// Altinn takes the policy as a file in the form field policyFile
func policyForm(policy string) ([]byte, string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="policyFile"; filename="policy.xml"`)
	header.Set("Content-Type", "application/xml")
	part, err := form.CreatePart(header)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write([]byte(policy)); err != nil {
		return nil, "", err
	}
	if err := form.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), form.FormDataContentType(), nil
}

func (c *Client) write(ctx context.Context, method, target, contentType string, body []byte, success int) error {
	token, err := c.tokenProvider.Token(ctx)
	if err != nil {
		return fmt.Errorf("getting a token for Altinn: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", contentType)
	request.Header.Set("Authorization", "Bearer "+token.Reveal())

	response, err := c.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("calling Altinn: %w", err)
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode == success {
		return nil
	}
	if response.StatusCode == http.StatusUnauthorized {
		c.tokenProvider.Refused(token)
	}
	return errors.New(responded(response))
}

func (c *Client) getResource(ctx context.Context, id string) (*resource, error) {
	if !resourceIDPattern.MatchString(id) {
		return nil, fmt.Errorf("expected a resource id of 4 or more of a-z, 0-9, _ and -, but was %q", id)
	}
	if slices.Contains(fixedRoutes, id) {
		return nil, fmt.Errorf("resource id %q is one of Altinn's routes, so Altinn can't return the resource", id)
	}

	resourceURL, err := url.JoinPath(c.baseURL, resourcePath, id)
	if err != nil {
		return nil, fmt.Errorf("building the URL of resource %s: %w", id, err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, resourceURL, nil)
	if err != nil {
		return nil, fmt.Errorf("building the request for resource %s: %w", id, err)
	}
	request.Header.Set("Accept", "application/json")

	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("getting resource %s from Altinn: %w", id, err)
	}
	defer func() { _ = response.Body.Close() }()

	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, fmt.Errorf("resource %s: %w", id, ErrNotFound)
	default:
		return nil, fmt.Errorf("getting resource %s from Altinn: %s", id, responded(response))
	}

	var r resource
	if err := json.NewDecoder(response.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("parsing resource %s from Altinn: %w", id, err)
	}
	return &r, nil
}

// The body is capped, so an error page in HTML does not flood the log
func responded(response *http.Response) string {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1024))
	if strings.TrimSpace(string(body)) == "" {
		return fmt.Sprintf("responded %d", response.StatusCode)
	}
	return fmt.Sprintf("responded %d: %s", response.StatusCode, body)
}

type resource struct {
	ResourceType          string              `json:"resourceType"`
	Title                 MultilingualText    `json:"title"`
	Description           MultilingualText    `json:"description"`
	RightDescription      MultilingualText    `json:"rightDescription"`
	Homepage              string              `json:"homepage"`
	ContactPoints         []ContactPoint      `json:"contactPoints"`
	Keywords              []Keyword           `json:"keywords"`
	Status                string              `json:"status"`
	ResourceReferences    []resourceReference `json:"resourceReferences"`
	HasCompetentAuthority competentAuthority  `json:"hasCompetentAuthority"`
}

type resourceReference struct {
	Reference     string `json:"reference"`
	ReferenceType string `json:"referenceType"`
}

type competentAuthority struct {
	Organization string `json:"organization"`
}

func (r *resource) toMaskinportenSchema(id string) *MaskinportenSchema {
	var scopes []string
	for _, reference := range r.ResourceReferences {
		if reference.ReferenceType == maskinportenScopeType {
			scopes = append(scopes, reference.Reference)
		}
	}
	return &MaskinportenSchema{
		ResourceID:            id,
		Scopes:                scopes,
		Title:                 r.Title,
		Description:           r.Description,
		DelegationDescription: r.RightDescription,
		Homepage:              r.Homepage,
		ContactPoints:         r.ContactPoints,
		Keywords:              r.Keywords,
		Status:                r.Status,
	}
}
