// Package report builds the printable reports of the club (member list, cash
// report, outstanding fees) from store data and renders them as PDF (via
// pdfdoc) or CSV. It does no access checks: the caller passes only data the
// login may see and asks only for columns its role may read (see
// Column.Scope).
package report

import (
	"strconv"
	"strings"
	"time"
)

// Text holds the texts and number formats of one language.
type Text struct {
	Lang string
	// DateLayout formats dates (Go layout).
	DateLayout string
	decimal    string
	thousands  string
	t          map[string]string
}

// T returns the text for key, or the key itself if it is missing.
func (l Text) T(key string) string {
	if s, ok := l.t[key]; ok {
		return s
	}
	return key
}

// Date formats t in the language's date format.
func (l Text) Date(t time.Time) string { return t.Format(l.DateLayout) }

// Money formats an amount in cents with the euro sign in the language's style.
func (l Text) Money(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	whole := strconv.FormatInt(cents/100, 10)
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteString(l.thousands)
		}
		b.WriteRune(r)
	}
	num := b.String() + l.decimal + pad2(cents%100)
	if l.Lang == "en" {
		return sign + "€" + num
	}
	return sign + num + " €"
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

var texts = map[string]Text{
	"de": {Lang: "de", DateLayout: "02.01.2006", decimal: ",", thousands: ".", t: map[string]string{
		"members.title": "Mitgliederliste", "period": "Zeitraum", "filter": "Gruppe/Abteilung", "all": "alle Mitglieder",
		"status": "Auswahl", "status.active": "Mitglieder im Zeitraum", "status.joined": "Eintritte im Zeitraum",
		"status.left": "Austritte im Zeitraum", "status.all": "alle Mitglieder (auch ausgetretene)",
		"created": "Erstellt am", "count": "Anzahl", "none": "Keine Mitglieder in dieser Auswahl.",
		"col.number": "Nr.", "col.name": "Name", "col.birthday": "Geburtstag", "col.entryDate": "Eintritt", "col.exitDate": "Austritt",
		"col.email": "E-Mail", "col.phone": "Telefon", "col.address": "Anschrift", "col.groups": "Gruppen", "col.sections": "Abteilungen",
		"col.roles": "Funktionen", "col.iban": "IBAN",
		"cash.title": "Kassenbericht", "opening": "Anfangsbestand", "closing": "Endbestand", "income": "Einnahmen",
		"expense": "Ausgaben", "result": "Ergebnis des Zeitraums", "total": "Summe", "uncategorized": "ohne Kategorie",
		"noBookings": "Keine Buchungen im Zeitraum.", "outstanding.title": "Offene Beiträge",
		"outstanding.none": "Keine offenen Beiträge im Zeitraum.", "col.claim": "Forderung", "col.paid": "bezahlt", "col.open": "offen",
	}},
	"en": {Lang: "en", DateLayout: "2006-01-02", decimal: ".", thousands: ",", t: map[string]string{
		"members.title": "Member list", "period": "Period", "filter": "Group/section", "all": "all members",
		"status": "Selection", "status.active": "Members in the period", "status.joined": "Joined in the period",
		"status.left": "Left in the period", "status.all": "All members (including former)",
		"created": "Created", "count": "Count", "none": "No members in this selection.",
		"col.number": "No.", "col.name": "Name", "col.birthday": "Birthday", "col.entryDate": "Joined", "col.exitDate": "Left",
		"col.email": "Email", "col.phone": "Phone", "col.address": "Address", "col.groups": "Groups", "col.sections": "Sections",
		"col.roles": "Roles", "col.iban": "IBAN",
		"cash.title": "Cash report", "opening": "Opening balance", "closing": "Closing balance", "income": "Income",
		"expense": "Expenses", "result": "Result of the period", "total": "Total", "uncategorized": "uncategorised",
		"noBookings": "No bookings in the period.", "outstanding.title": "Outstanding fees",
		"outstanding.none": "No outstanding fees in the period.", "col.claim": "Amount due", "col.paid": "Paid", "col.open": "Outstanding",
	}},
	"fr": {Lang: "fr", DateLayout: "02/01/2006", decimal: ",", thousands: " ", t: map[string]string{
		"members.title": "Liste des membres", "period": "Période", "filter": "Groupe/section", "all": "tous les membres",
		"status": "Sélection", "status.active": "Membres pendant la période", "status.joined": "Adhésions pendant la période",
		"status.left": "Départs pendant la période", "status.all": "Tous les membres (anciens compris)",
		"created": "Créé le", "count": "Nombre", "none": "Aucun membre dans cette sélection.",
		"col.number": "N°", "col.name": "Nom", "col.birthday": "Date de naissance", "col.entryDate": "Adhésion", "col.exitDate": "Départ",
		"col.email": "E-mail", "col.phone": "Téléphone", "col.address": "Adresse", "col.groups": "Groupes", "col.sections": "Sections",
		"col.roles": "Fonctions", "col.iban": "IBAN",
		"cash.title": "Rapport de caisse", "opening": "Solde initial", "closing": "Solde final", "income": "Recettes",
		"expense": "Dépenses", "result": "Résultat de la période", "total": "Total", "uncategorized": "sans catégorie",
		"noBookings": "Aucune écriture pendant la période.", "outstanding.title": "Cotisations impayées",
		"outstanding.none": "Aucune cotisation impayée pendant la période.", "col.claim": "Montant dû", "col.paid": "Payé",
		"col.open": "Restant dû",
	}},
}

// Labels returns the texts of a language (de, en, fr); others fall back to English.
func Labels(lang string) Text {
	if l, ok := texts[lang]; ok {
		return l
	}
	return texts["en"]
}
