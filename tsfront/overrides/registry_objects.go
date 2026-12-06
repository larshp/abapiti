package overrides

import "github.com/oisee/abapiti/hir"

// Object parse clocks measure durations only; they never expose epoch time.
// Keep these adaptations pinned to the reviewed consumers rather than changing Date.
func registryObjectParsers() []Entry {
	return []Entry{
		{FullSource: true, ID: "abaplint-object-functiongroup-text-xml", Key: Key{"src/objects/function_group.ts", "FunctionGroup.getTextSymbols", "KindMethodDeclaration"}, SHA256: "4815636396a262741c4c95ca5c916c1b1c7398608d50a68f8ed9ddfd7d6997b9", Rationale: "same reviewed XML options as AbstractObject.parseRaw2; keep the source catch and text extraction", Expressions: map[string]func() *hir.Expr{
			`new XMLParser({parseTagValue: false, ignoreAttributes: true, trimValues: false}).parse(found.getRaw())`: objectTextXML,
		}},
		{ID: "abaplint-object-behaviordefinition-parse", Key: Key{"src/objects/behavior_definition.ts", "BehaviorDefinition.parse", "KindMethodDeclaration"}, SHA256: "b3f738dad1793f86b7a308986cd3ae7f7322d735d6f605dbd27a5bcc18d98158", Rationale: "parse duration is telemetry only", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-cdstype-parse", Key: Key{"src/objects/cds_type.ts", "CDSType.parse", "KindMethodDeclaration"}, SHA256: "84d8596ca4bd0d546523825a794eb7b1938f44209036d40cce65516672025cbc", Rationale: "parse duration is telemetry only", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-authorizationcheckfield-parse", Key: Key{"src/objects/authorization_check_field.ts", "AuthorizationCheckField.parse", "KindMethodDeclaration"}, SHA256: "8f4b36223cecc032a17179953ad2f0bdb736ace8279f7a523ec93168adb561eb", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-cdsmetadataextension-parse", Key: Key{"src/objects/cds_metadata_extension.ts", "CDSMetadataExtension.parse", "KindMethodDeclaration"}, SHA256: "1df3243fc8495a38af349c171e76315f01c67192ee18bf951d7c84b551b0234e", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-datadefinition-parse", Key: Key{"src/objects/data_definition.ts", "DataDefinition.parse", "KindMethodDeclaration"}, SHA256: "d849f2145c2490e6178e720b4fcc4532647510f5c6c00af057d62abda9d159bc", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-dataelement-parse", Key: Key{"src/objects/data_element.ts", "DataElement.parse", "KindMethodDeclaration"}, SHA256: "7f96f9531f4a3fed1fce45e452dd1d03c9a1a5dc76bc3b8f6532513f7502bbe0", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock, "JSON.parse(jsonFile.getRaw())": objectAFFJSON}},
		{ID: "abaplint-object-domain-parse", Key: Key{"src/objects/domain.ts", "Domain.parse", "KindMethodDeclaration"}, SHA256: "86f9d6fd014fc230953332a7fb057288cc7d68d9ae2bdc36ee9cee326db29fd7", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock, "JSON.parse(jsonFile.getRaw())": objectAFFJSON}},
		{ID: "abaplint-object-enhancementimplementation-parse", Key: Key{"src/objects/enhancement_implementation.ts", "EnhancementImplementation.parse", "KindMethodDeclaration"}, SHA256: "378d0929313e404477e66b0954fb29063d57813837b08839b48676387d4f85e7", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-extensionindex-parse", Key: Key{"src/objects/extension_index.ts", "ExtensionIndex.parse", "KindMethodDeclaration"}, SHA256: "0913812af126b9468177d252f455a95351a8b6fa8d74214a84fe33da9c7f668e", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-icfservice-parse", Key: Key{"src/objects/icf_service.ts", "ICFService.parse", "KindMethodDeclaration"}, SHA256: "ea0e70f1fb674947292dd4ebeeca06ecf67fd2df8bdc4daab69fa0b82b45d730", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-lockobject-parse", Key: Key{"src/objects/lock_object.ts", "LockObject.parse", "KindMethodDeclaration"}, SHA256: "54298bf051b4bf83fcdf7ea9bae2ac4167946f909a32f94bdc0011502fa6ede6", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-maintenanceandtransportobject-parse", Key: Key{"src/objects/maintenance_and_transport_object.ts", "MaintenanceAndTransportObject.parse", "KindMethodDeclaration"}, SHA256: "b6109e1764550eb802a043bc7ffbc3b1dfa15c4993d42d983bc4b4ade2fadb2a", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-mimeobject-parse", Key: Key{"src/objects/mime_object.ts", "MIMEObject.parse", "KindMethodDeclaration"}, SHA256: "efe879709106ca860af8729b83a655e09ac852dfebf4ca673f68852bba3cd611", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-numberrange-parse", Key: Key{"src/objects/number_range.ts", "NumberRange.parse", "KindMethodDeclaration"}, SHA256: "2e1fec09cbf9e14097f876f09d8c0d444f6994071a137a34cf7fda5e80cbb72a", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-proxyobject-parse", Key: Key{"src/objects/proxy_object.ts", "ProxyObject.parse", "KindMethodDeclaration"}, SHA256: "240cfa32fe282be593afaf9f5f878beecca998a2dfb6c84f193a2be2a137bf9a", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-transaction-parse", Key: Key{"src/objects/transaction.ts", "Transaction.parse", "KindMethodDeclaration"}, SHA256: "f0408bb5ae69e06c760239d80ad4052c3429003f85fb9a6668d9109d4c8794b0", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
		{ID: "abaplint-object-webmime-parse", Key: Key{"src/objects/web_mime.ts", "WebMIME.parse", "KindMethodDeclaration"}, SHA256: "33255e9a2e75f4e93344fa1e76038a70f80df8a40d1b30d0dacc8a291ebb9438", Rationale: "parse duration is telemetry only; AFF uses the strict JSON graph adapter", Expressions: map[string]func() *hir.Expr{"Date.now()": TelemetryClock}},
	}
}

func objectTextXML() *hir.Expr {
	typ := hir.Type{Kind: hir.InterfaceRef, Name: "src/files/_ifile.ts.IFile"}
	file := &hir.Expr{Kind: hir.Narrow, Type: typ, X: hir.V("found", hir.T(hir.Optional, typ))}
	raw := &hir.Expr{Kind: hir.VirtualCall, Name: "getRaw", Type: hir.T(hir.String), X: file}
	return &hir.Expr{Kind: hir.RuntimeOp, Op: "xml.parseSubset", Type: hir.T(hir.Dynamic), X: raw}
}

func objectAFFJSON() *hir.Expr {
	typ := hir.Type{Kind: hir.InterfaceRef, Name: "src/files/_ifile.ts.IFile"}
	file := &hir.Expr{Kind: hir.Narrow, Type: typ, X: hir.V("jsonFile", hir.T(hir.Optional, typ))}
	raw := &hir.Expr{Kind: hir.VirtualCall, Name: "getRaw", Type: hir.T(hir.String), X: file}
	return &hir.Expr{Kind: hir.RuntimeOp, Op: "json.parseSubset", Type: hir.T(hir.Dynamic), X: raw}
}
