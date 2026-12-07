package decompiler

import (
	tlsv3 "github.com/envoyproxy/go-control-plane/envoy/extensions/transport_sockets/tls/v3"
	"github.com/envoy-little-lang/ell/internal/ir"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func (l *liftContext) tryLiftDownstreamTls(dtc *tlsv3.DownstreamTlsContext, protoPath string) (*ir.TlsContextSpec, bool) {
	if dtc == nil {
		return nil, false
	}
	ft := newFieldTracker(dtc)
	out := &ir.TlsContextSpec{
		IsDownstream: true,
	}

	if ctc := dtc.GetCommonTlsContext(); ctc != nil {
		if !l.tryLiftCommonTlsContext(ctc, out, joinProtoPath(protoPath, "common_tls_context")) {
			return nil, false
		}
		ft.markByName("common_tls_context")
	}

	if dtc.RequireClientCertificate != nil {
		ft.markByName("require_client_certificate")
		out.RequireClientCertificate = liftBoolPtr(dtc.RequireClientCertificate)
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	l.stats.Tier1Nodes++
	return out, true
}

func (l *liftContext) tryLiftUpstreamTls(utc *tlsv3.UpstreamTlsContext, protoPath string) (*ir.TlsContextSpec, bool) {
	if utc == nil {
		return nil, false
	}
	ft := newFieldTracker(utc)
	out := &ir.TlsContextSpec{
		IsDownstream: false,
	}

	if ctc := utc.GetCommonTlsContext(); ctc != nil {
		if !l.tryLiftCommonTlsContext(ctc, out, joinProtoPath(protoPath, "common_tls_context")) {
			return nil, false
		}
		ft.markByName("common_tls_context")
	}

	if utc.Sni != "" {
		ft.markByName("sni")
		out.SNI = utc.Sni
	}

	if utc.AllowRenegotiation {
		ft.markByName("allow_renegotiation")
		out.AllowRenegotiation = true
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	l.stats.Tier1Nodes++
	return out, true
}

// tryLiftCommonTlsContext flattens CommonTlsContext and TlsParameters onto
// TlsContextSpec, routing non-overlapping unmodeled inner fields into nested
// raw { common_tls_context = { ... } } and returning false (triggering Tier-2
// fallback) whenever inner unknown wire fields or colliding inner structures
// prevent lossless Tier-1 flattening.
func (l *liftContext) tryLiftCommonTlsContext(ctc *tlsv3.CommonTlsContext, out *ir.TlsContextSpec, protoPath string) bool {
	ctcFT := newFieldTracker(ctc)
	if ctcFT.hasUnknownBytes() {
		return false
	}

	// If CommonTlsContext is explicitly present as an empty submessage, preserve
	// presence via schema-native common_tls_context {}.
	if isMessageEmpty(ctc.ProtoReflect()) {
		out.ExtraFields = append(out.ExtraFields, ir.FieldEntry{
			Name:  "common_tls_context",
			Value: &ir.ObjectValue{},
		})
		sortFieldEntries(out.ExtraFields)
		l.stats.Tier2Nodes++
		return true
	}

	var ctcResiduals []ir.FieldEntry

	// tls_params (#1) — flattened!
	if tp := ctc.GetTlsParams(); tp != nil {
		tpPath := joinProtoPath(protoPath, "tls_params")
		tpFT := newFieldTracker(tp)
		if tpFT.hasUnknownBytes() {
			return false
		}
		if isMessageEmpty(tp.ProtoReflect()) {
			// Leave tls_params unmarked on ctcFT so it lands as tls_params = {} in common_tls_context raw.
		} else {
			ctcFT.markByName("tls_params")
			if tp.TlsMinimumProtocolVersion != tlsv3.TlsParameters_TLS_AUTO {
				tpFT.markByName("tls_minimum_protocol_version")
				name, _ := enumValueNameOrOpen(tp.TlsMinimumProtocolVersion.Descriptor(), protoreflect.EnumNumber(tp.TlsMinimumProtocolVersion))
				out.MinVersion = name
			}
			if tp.TlsMaximumProtocolVersion != tlsv3.TlsParameters_TLS_AUTO {
				tpFT.markByName("tls_maximum_protocol_version")
				name, _ := enumValueNameOrOpen(tp.TlsMaximumProtocolVersion.Descriptor(), protoreflect.EnumNumber(tp.TlsMaximumProtocolVersion))
				out.MaxVersion = name
			}
			if len(tp.CipherSuites) > 0 {
				tpFT.markByName("cipher_suites")
				out.CipherSuites = append([]string(nil), tp.CipherSuites...)
			}
			if tpRes := tpFT.collectResidualEntries(l, tpPath); len(tpRes) > 0 {
				ctcResiduals = append(ctcResiduals, ir.FieldEntry{
					Name:  "tls_params",
					Value: &ir.ObjectValue{Entries: tpRes},
				})
			}
		}
	}

	// tls_certificates (#2)
	if len(ctc.TlsCertificates) > 0 {
		ctcFT.markByName("tls_certificates")
		for i, cert := range ctc.TlsCertificates {
			if cert == nil {
				continue
			}
			out.Certificates = append(out.Certificates, l.liftTlsCertificate(cert, joinIndexPath(protoPath, "tls_certificates", i)))
		}
	}

	// tls_certificate_sds_secret_configs (#6)
	if len(ctc.TlsCertificateSdsSecretConfigs) > 0 {
		sdsList := make([]*ir.SDSRefValue, 0, len(ctc.TlsCertificateSdsSecretConfigs))
		allOK := true
		for i, sc := range ctc.TlsCertificateSdsSecretConfigs {
			ref, ok := l.tryLiftSdsSecretConfig(sc, joinIndexPath(protoPath, "tls_certificate_sds_secret_configs", i))
			if !ok {
				allOK = false
				break
			}
			sdsList = append(sdsList, ref)
		}
		if allOK {
			ctcFT.markByName("tls_certificate_sds_secret_configs")
			out.CertificateSDS = sdsList
		}
	}

	// validation_context_type oneof (#3 validation_context, #7 validation_context_sds_secret_config, #8 combined_validation_context)
	switch vc := ctc.ValidationContextType.(type) {
	case *tlsv3.CommonTlsContext_ValidationContext:
		if vc.ValidationContext != nil {
			ctcFT.markByName("validation_context")
			out.Validation = l.liftValidationContext(vc.ValidationContext, joinProtoPath(protoPath, "validation_context"))
		}
	case *tlsv3.CommonTlsContext_ValidationContextSdsSecretConfig:
		if vc.ValidationContextSdsSecretConfig != nil {
			if ref, ok := l.tryLiftSdsSecretConfig(vc.ValidationContextSdsSecretConfig, joinProtoPath(protoPath, "validation_context_sds_secret_config")); ok {
				ctcFT.markByName("validation_context_sds_secret_config")
				out.ValidationSDS = ref
			}
		}
	case *tlsv3.CommonTlsContext_CombinedValidationContext:
		if vc.CombinedValidationContext != nil {
			cvcMsg := vc.CombinedValidationContext
			cvcPath := joinProtoPath(protoPath, "combined_validation_context")
			cvcFT := newFieldTracker(cvcMsg)
			cvcSpec := &ir.CombinedValidationContextSpec{}
			sdsOK := true
			if cvcMsg.ValidationContextSdsSecretConfig != nil {
				if ref, ok := l.tryLiftSdsSecretConfig(cvcMsg.ValidationContextSdsSecretConfig, joinProtoPath(cvcPath, "validation_context_sds_secret_config")); ok {
					cvcFT.markByName("validation_context_sds_secret_config")
					cvcSpec.ValidationSDS = ref
				} else {
					sdsOK = false
				}
			}
			if sdsOK {
				if cvcMsg.DefaultValidationContext != nil {
					cvcFT.markByName("default_validation_context")
					cvcSpec.DefaultValidation = l.liftValidationContext(cvcMsg.DefaultValidationContext, joinProtoPath(cvcPath, "default_validation_context"))
				}
				cvcFT.finalize(l, &cvcSpec.Passthrough, cvcPath)
				ctcFT.markByName("combined_validation_context")
				out.CombinedValidation = cvcSpec
			}
		}
	}

	// alpn_protocols (#4)
	if len(ctc.AlpnProtocols) > 0 {
		ctcFT.markByName("alpn_protocols")
		out.ALPNProtocols = append([]string(nil), ctc.AlpnProtocols...)
	}

	// Collect any non-overlapping residual fields on CommonTlsContext (e.g.,
	// combined_validation_context, key_log, custom_handshaker, etc.).
	ctcResiduals = append(ctcResiduals, ctcFT.collectResidualEntries(l, protoPath)...)
	if len(ctcResiduals) > 0 {
		parentName := protoreflect.FullName("envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext")
		if out.IsDownstream {
			parentName = "envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext"
		}
		appendNestedResidual(l, &out.Passthrough, parentName, "common_tls_context", ctcResiduals)
	}
	return true
}

func (l *liftContext) liftTlsCertificate(cert *tlsv3.TlsCertificate, protoPath string) *ir.TlsCertificateSpec {
	ft := newFieldTracker(cert)
	out := &ir.TlsCertificateSpec{}

	if cert.CertificateChain != nil {
		ft.markByName("certificate_chain")
		out.Chain = l.liftDataSource(cert.CertificateChain, joinProtoPath(protoPath, "certificate_chain"))
	}
	if cert.PrivateKey != nil {
		ft.markByName("private_key")
		out.PrivateKey = l.liftDataSource(cert.PrivateKey, joinProtoPath(protoPath, "private_key"))
	}
	if cert.Password != nil {
		ft.markByName("password")
		out.Password = l.liftDataSource(cert.Password, joinProtoPath(protoPath, "password"))
	}
	if cert.OcspStaple != nil {
		ft.markByName("ocsp_staple")
		out.OCSPStaple = l.liftDataSource(cert.OcspStaple, joinProtoPath(protoPath, "ocsp_staple"))
	}
	if cert.WatchedDirectory != nil {
		ft.markByName("watched_directory")
		out.WatchedDirectory = l.liftTypedMessage(cert.WatchedDirectory.ProtoReflect(), "", joinProtoPath(protoPath, "watched_directory"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftValidationContext(vc *tlsv3.CertificateValidationContext, protoPath string) *ir.ValidationContextSpec {
	ft := newFieldTracker(vc)
	out := &ir.ValidationContextSpec{}

	if vc.TrustedCa != nil {
		ft.markByName("trusted_ca")
		out.TrustedCA = l.liftDataSource(vc.TrustedCa, joinProtoPath(protoPath, "trusted_ca"))
	}
	if vc.Crl != nil {
		ft.markByName("crl")
		out.CRL = l.liftDataSource(vc.Crl, joinProtoPath(protoPath, "crl"))
	}
	if len(vc.MatchTypedSubjectAltNames) > 0 {
		ft.markByName("match_typed_subject_alt_names")
		for i, san := range vc.MatchTypedSubjectAltNames {
			if san == nil {
				continue
			}
			out.MatchTypedSubjectAltNames = append(
				out.MatchTypedSubjectAltNames,
				l.liftTypedMessage(san.ProtoReflect(), "", joinIndexPath(protoPath, "match_typed_subject_alt_names", i)),
			)
		}
	}
	if vc.OnlyVerifyLeafCertCrl {
		ft.markByName("only_verify_leaf_cert_crl")
		out.OnlyVerifyLeafCertCRL = true
	}
	if vc.WatchedDirectory != nil {
		ft.markByName("watched_directory")
		out.WatchedDirectory = l.liftTypedMessage(vc.WatchedDirectory.ProtoReflect(), "", joinProtoPath(protoPath, "watched_directory"))
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}

func (l *liftContext) liftSecret(s *tlsv3.Secret, protoPath string) *ir.SecretSpec {
	l.stats.Tier1Nodes++
	ft := newFieldTracker(s)
	out := &ir.SecretSpec{}

	if s.Name != "" {
		ft.markByName("name")
		out.Name = s.Name
	}

	switch t := s.Type.(type) {
	case *tlsv3.Secret_TlsCertificate:
		if t.TlsCertificate != nil {
			ft.markByName("tls_certificate")
			out.Kind = ir.SecretTlsCertificate
			out.TlsCertificate = l.liftTlsCertificate(t.TlsCertificate, joinProtoPath(protoPath, "tls_certificate"))
		}
	case *tlsv3.Secret_ValidationContext:
		if t.ValidationContext != nil {
			ft.markByName("validation_context")
			out.Kind = ir.SecretValidationContext
			out.ValidationContext = l.liftValidationContext(t.ValidationContext, joinProtoPath(protoPath, "validation_context"))
		}
	case *tlsv3.Secret_SessionTicketKeys:
		if t.SessionTicketKeys != nil && len(t.SessionTicketKeys.ProtoReflect().GetUnknown()) == 0 {
			stkFT := newFieldTracker(t.SessionTicketKeys)
			stkFT.markByName("keys")
			if !stkFT.hasUnconsumedFields() {
				ft.markByName("session_ticket_keys")
				out.Kind = ir.SecretSessionTicketKeys
				stkPath := joinProtoPath(protoPath, "session_ticket_keys")
				for i, k := range t.SessionTicketKeys.Keys {
					if k == nil {
						continue
					}
					out.SessionTicketKeys = append(out.SessionTicketKeys, l.liftDataSource(k, joinIndexPath(stkPath, "keys", i)))
				}
			}
		}
	case *tlsv3.Secret_GenericSecret:
		if t.GenericSecret != nil && len(t.GenericSecret.ProtoReflect().GetUnknown()) == 0 {
			gsFT := newFieldTracker(t.GenericSecret)
			gsFT.markByName("secret")
			if !gsFT.hasUnconsumedFields() && t.GenericSecret.Secret != nil {
				ft.markByName("generic_secret")
				out.Kind = ir.SecretGenericSecret
				out.GenericSecret = l.liftDataSource(t.GenericSecret.Secret, joinProtoPath(protoPath, "generic_secret.secret"))
			}
		}
	}

	ft.finalize(l, &out.Passthrough, protoPath)
	return out
}
