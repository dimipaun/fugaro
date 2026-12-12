package bitbucket

// DefaultOAuthRoot is where Bitbucket Cloud's OAuth endpoints live. It is a
// host of its own: the REST API's root is api.bitbucket.org, and a consumer's
// own credentials are presented to bitbucket.org alone.
const DefaultOAuthRoot = "https://bitbucket.org"
