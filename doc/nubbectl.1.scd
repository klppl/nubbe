nubbectl(1)

# NAME

nubbectl - Manage a running instance of the Nubbe IRC bouncer

# SYNOPSIS

*nubbectl* [options...] <command...>

# DESCRIPTION

nubbectl sends a _BouncerServ_ command to a running nubbed instance. See the
_IRC SERVICE_ section in *nubbed*(1) for more information.

nubbectl requires a _listen unix+admin://_ directive in the Nubbe configuration
file. nubbectl needs to be run with write permissions on the Nubbe admin socket.

# OPTIONS

*-h, -help*
	Show help message and quit.

*-config* <path>
	Path to the config file. If unset, the default config file path is used,
	if any.

# AUTHORS

Nubbe is an independent fork of soju, originally written by Simon Ser and the
soju contributors. For more information about Nubbe development, see
<https://github.com/klppl/nubbe>.

# SEE ALSO

*nubbed*(1)
