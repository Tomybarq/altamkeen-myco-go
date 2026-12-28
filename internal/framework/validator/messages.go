package validator

// catalog holds the localized validation messages. Templates use :attribute
// (the field name) and :min / :max (the rule parameter).
var catalog = map[string]map[string]string{
	"en": {
		"required": "The :attribute field is required.",
		"string":   "The :attribute field must be a string.",
		"integer":  "The :attribute field must be an integer.",
		"numeric":  "The :attribute field must be a number.",
		"boolean":  "The :attribute field must be true or false.",
		"email":    "The :attribute field must be a valid email address.",
		"uuid":     "The :attribute field must be a valid UUID.",
		"date":     "The :attribute field must be a valid date.",
		"min":      "The :attribute field must be at least :min.",
		"max":      "The :attribute field must not be greater than :max.",
		"in":       "The selected :attribute is invalid.",
		"exists":   "The selected :attribute does not exist.",
		"unique":   "The :attribute has already been taken.",
		"nullable": "",
	},
	"ar": {
		"required": "حقل :attribute مطلوب.",
		"string":   "يجب أن يكون حقل :attribute نصًا.",
		"integer":  "يجب أن يكون حقل :attribute عددًا صحيحًا.",
		"numeric":  "يجب أن يكون حقل :attribute رقمًا.",
		"boolean":  "يجب أن تكون قيمة حقل :attribute صحيحة أو خاطئة.",
		"email":    "يجب أن يكون حقل :attribute بريدًا إلكترونيًا صالحًا.",
		"uuid":     "يجب أن يكون حقل :attribute معرّف UUID صالحًا.",
		"date":     "يجب أن يكون حقل :attribute تاريخًا صالحًا.",
		"min":      "يجب ألا تقل قيمة حقل :attribute عن :min.",
		"max":      "يجب ألا تزيد قيمة حقل :attribute عن :max.",
		"in":       "القيمة المختارة لحقل :attribute غير صالحة.",
		"exists":   "القيمة المختارة لحقل :attribute غير موجودة.",
		"unique":   "قيمة حقل :attribute مستخدمة بالفعل.",
		"nullable": "",
	},
}
